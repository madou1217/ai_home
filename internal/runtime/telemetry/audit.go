package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRateLimiterMaxKeys = 4096
	defaultRateLimiterIdleTTL = 10 * time.Minute
	redactedPlaceholder       = "[REDACTED]"
)

// RateLimiterConfig configures a per-IP / per-peer token-bucket rate limiter.
type RateLimiterConfig struct {
	// Rate is tokens replenished per second (must be > 0).
	Rate float64
	// Burst is maximum bucket capacity (must be >= 1).
	Burst int
	// MaxKeys bounds tracked keys to prevent memory exhaustion under IP spraying.
	MaxKeys int
	// IdleTTL evicts buckets inactive longer than IdleTTL.
	IdleTTL time.Duration
	// KeyFunc extracts the rate-limit key from an HTTP request. Defaults to the
	// canonical remote IP (ignoring spoofable proxy headers).
	KeyFunc func(*http.Request) string
	// OnReject is invoked when a request is rejected by Middleware.
	OnReject func(key string, r *http.Request)
	// Now allows deterministic clock injection (defaults to time.Now).
	Now func() time.Time
}

type tokenBucket struct {
	tokens   float64
	lastRef  time.Time
	lastSeen time.Time
}

// RateLimiter enforces per-key token-bucket rate limiting for anti-exhaustion (H06).
type RateLimiter struct {
	mu       sync.Mutex
	rate     float64
	burst    float64
	maxKeys  int
	idleTTL  time.Duration
	keyFunc  func(*http.Request) string
	onReject func(key string, r *http.Request)
	now      func() time.Time
	buckets  map[string]*tokenBucket
}

// NewRateLimiter creates a bounded token-bucket limiter with safe defaults.
func NewRateLimiter(cfg RateLimiterConfig) *RateLimiter {
	rate := cfg.Rate
	if rate <= 0 {
		rate = 20
	}
	burst := cfg.Burst
	if burst < 1 {
		burst = int(math.Ceil(rate))
		if burst < 1 {
			burst = 1
		}
	}
	maxKeys := cfg.MaxKeys
	if maxKeys <= 0 {
		maxKeys = defaultRateLimiterMaxKeys
	}
	idleTTL := cfg.IdleTTL
	if idleTTL <= 0 {
		idleTTL = defaultRateLimiterIdleTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	keyFn := cfg.KeyFunc
	if keyFn == nil {
		keyFn = defaultRequestKey
	}
	return &RateLimiter{
		rate:     rate,
		burst:    float64(burst),
		maxKeys:  maxKeys,
		idleTTL:  idleTTL,
		keyFunc:  keyFn,
		onReject: cfg.OnReject,
		now:      nowFn,
		buckets:  make(map[string]*tokenBucket),
	}
}

func defaultRequestKey(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if addr == "" {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(addr)
	if err == nil && host != "" {
		return host
	}
	return addr
}

// Allow consumes 1 token for key and reports whether the request is permitted.
func (l *RateLimiter) Allow(key string) bool {
	return l.AllowN(key, 1)
}

// AllowN consumes n tokens for key and reports whether the request is permitted.
func (l *RateLimiter) AllowN(key string, n int) bool {
	if l == nil || n <= 0 {
		return true
	}
	key = sanitizeMetricToken(key, "unknown")
	now := l.now()
	cost := float64(n)

	l.mu.Lock()
	defer l.mu.Unlock()

	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.maxKeys {
			l.evictLocked(now)
		}
		b = &tokenBucket{
			tokens:   l.burst,
			lastRef:  now,
			lastSeen: now,
		}
		l.buckets[key] = b
	} else {
		elapsed := now.Sub(b.lastRef).Seconds()
		if elapsed > 0 {
			b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
			b.lastRef = now
		}
		b.lastSeen = now
	}
	if b.tokens < cost {
		return false
	}
	b.tokens -= cost
	return true
}

// RetryAfter returns the estimated duration until 1 token becomes available.
func (l *RateLimiter) RetryAfter(key string) time.Duration {
	if l == nil {
		return 0
	}
	key = sanitizeMetricToken(key, "unknown")
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		return 0
	}
	elapsed := now.Sub(b.lastRef).Seconds()
	tokens := b.tokens
	if elapsed > 0 {
		tokens = math.Min(l.burst, tokens+elapsed*l.rate)
	}
	if tokens >= 1 {
		return 0
	}
	need := 1 - tokens
	wait := time.Duration(math.Ceil((need / l.rate) * float64(time.Second)))
	if wait < time.Second {
		wait = time.Second
	}
	return wait
}

func (l *RateLimiter) evictLocked(now time.Time) {
	var oldestKey string
	var oldestTime time.Time
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) >= l.idleTTL {
			delete(l.buckets, k)
			continue
		}
		if oldestKey == "" || b.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastSeen
		}
	}
	if len(l.buckets) >= l.maxKeys && oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

// Middleware wraps next with per-IP/per-peer rate limiting, returning HTTP 429
// with Retry-After when the caller exceeds the configured budget.
func (l *RateLimiter) Middleware(next http.Handler) http.Handler {
	if l == nil || next == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := l.keyFunc(r)
		if !l.Allow(key) {
			if l.onReject != nil {
				l.onReject(key, r)
			}
			wait := l.RetryAfter(key)
			secs := int(math.Ceil(wait.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error":"rate_limit_exceeded"}` + "\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuditEvent is a single structured security audit log entry.
type AuditEvent struct {
	Timestamp string         `json:"timestamp"`
	Category  string         `json:"category"`
	Action    string         `json:"action"`
	Actor     string         `json:"actor,omitempty"`
	Target    string         `json:"target,omitempty"`
	Outcome   string         `json:"outcome"`
	Reason    string         `json:"reason,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// AuditLoggerConfig configures an append-only redacted JSONL audit logger.
type AuditLoggerConfig struct {
	FilePath     string
	Writer       io.Writer
	MaxFileBytes int64
	SyncOnWrite  bool
}

// SecurityAuditLogger appends redacted JSONL security events atomically.
type SecurityAuditLogger struct {
	mu           sync.Mutex
	filePath     string
	file         *os.File
	writer       io.Writer
	maxFileBytes int64
	syncOnWrite  bool
	closed       bool
}

// NewSecurityAuditLogger opens or attaches a JSONL audit sink with 0600 mode.
func NewSecurityAuditLogger(cfg AuditLoggerConfig) (*SecurityAuditLogger, error) {
	if cfg.Writer == nil && strings.TrimSpace(cfg.FilePath) == "" {
		return nil, errors.New("telemetry_audit_sink_required")
	}
	logger := &SecurityAuditLogger{
		filePath:     strings.TrimSpace(cfg.FilePath),
		writer:       cfg.Writer,
		maxFileBytes: cfg.MaxFileBytes,
		syncOnWrite:  cfg.SyncOnWrite,
	}
	if logger.filePath != "" {
		if err := os.MkdirAll(filepath.Dir(logger.filePath), 0o700); err != nil {
			return nil, fmt.Errorf("create audit log directory: %w", err)
		}
		f, err := os.OpenFile(logger.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, fmt.Errorf("open audit log: %w", err)
		}
		logger.file = f
		logger.writer = f
	}
	return logger, nil
}

// Log redacts secrets/tokens/keys and appends one JSONL audit event.
func (a *SecurityAuditLogger) Log(ev AuditEvent) error {
	if a == nil {
		return nil
	}
	if strings.TrimSpace(ev.Timestamp) == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	sanitized := AuditEvent{
		Timestamp: ev.Timestamp,
		Category:  sanitizeMetricToken(ev.Category, "security"),
		Action:    sanitizeMetricToken(ev.Action, "event"),
		Actor:     RedactString(ev.Actor),
		Target:    RedactString(ev.Target),
		Outcome:   sanitizeMetricToken(ev.Outcome, "recorded"),
		Reason:    RedactString(ev.Reason),
		Details:   RedactMap(ev.Details),
	}
	line, err := json.Marshal(sanitized)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return errors.New("telemetry_audit_logger_closed")
	}
	if a.file != nil && a.maxFileBytes > 0 {
		if info, statErr := a.file.Stat(); statErr == nil && info.Size()+int64(len(line)) > a.maxFileBytes {
			_ = a.rotateLocked()
		}
	}
	n, err := a.writer.Write(line)
	if err != nil {
		return err
	}
	if n != len(line) {
		return io.ErrShortWrite
	}
	if a.syncOnWrite && a.file != nil {
		return a.file.Sync()
	}
	return nil
}

func (a *SecurityAuditLogger) rotateLocked() error {
	if a.file == nil || a.filePath == "" {
		return nil
	}
	_ = a.file.Sync()
	_ = a.file.Close()
	backup := a.filePath + ".1"
	_ = os.Remove(backup)
	_ = os.Rename(a.filePath, backup)
	f, err := os.OpenFile(a.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		a.file = nil
		a.closed = true
		return err
	}
	a.file = f
	a.writer = f
	return nil
}

// Close flushes and closes the underlying audit log file if owned.
func (a *SecurityAuditLogger) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	if a.file != nil {
		syncErr := a.file.Sync()
		closeErr := a.file.Close()
		a.file = nil
		return errors.Join(syncErr, closeErr)
	}
	return nil
}

var (
	sensitiveKeyFragments = []string{
		"token", "secret", "password", "passwd", "apikey", "api_key",
		"managementkey", "management_key", "authorization", "cookie",
		"credential", "private_key", "privatekey", "session_key",
		"sessionkey", "bearer", "client_secret", "refresh", "passphrase",
	}
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reAuthHeader    = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{6,}`)
	reAPIKeyPrefix  = regexp.MustCompile(`\b(sk|aih|ghp|gho|xoxb|xoxp|AKIA)[-_A-Za-z0-9]{10,}\b`)
	reJWT           = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reURLUserInfo   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s@]+)@`)
	reQuerySecret   = regexp.MustCompile(`(?i)([?&](?:token|access_token|refresh_token|api_key|apikey|secret|password|management_key|key)=)([^&\s]+)`)
)

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

// RedactString scrubs PEM private keys, bearer/basic credentials, API keys,
// JWTs, URL userinfo, and sensitive query parameters from free-form strings.
func RedactString(s string) string {
	if s == "" {
		return s
	}
	out := rePEMPrivateKey.ReplaceAllString(s, "[REDACTED_PRIVATE_KEY]")
	out = reAuthHeader.ReplaceAllString(out, "$1 "+redactedPlaceholder)
	out = reJWT.ReplaceAllString(out, "[REDACTED_JWT]")
	out = reAPIKeyPrefix.ReplaceAllString(out, "$1-"+redactedPlaceholder)
	out = reURLUserInfo.ReplaceAllString(out, "$1"+redactedPlaceholder+"@")
	out = reQuerySecret.ReplaceAllString(out, "$1"+redactedPlaceholder)
	return out
}

// RedactMap deep-copies and redacts sensitive keys and secret-bearing values.
func RedactMap(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = RedactValue(k, v)
	}
	return out
}

// RedactValue recursively redacts any value according to its key name and content.
func RedactValue(key string, v any) any {
	if isSensitiveKey(key) {
		return redactedPlaceholder
	}
	switch typed := v.(type) {
	case nil:
		return nil
	case string:
		return RedactString(typed)
	case []byte:
		return RedactString(string(typed))
	case map[string]any:
		return RedactMap(typed)
	case map[string]string:
		out := make(map[string]string, len(typed))
		for k, val := range typed {
			if isSensitiveKey(k) {
				out[k] = redactedPlaceholder
			} else {
				out[k] = RedactString(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = RedactValue("", item)
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, item := range typed {
			out[i] = RedactString(item)
		}
		return out
	default:
		return v
	}
}

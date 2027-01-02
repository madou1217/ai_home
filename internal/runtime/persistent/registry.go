// Package persistent stores only the address and recovery metadata for Go
// persistent sessions. Credentials and prompt content never enter this store.
package persistent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

var (
	ErrInvalidRegistry = errors.New("persistent session registry entry invalid")
	ErrRegistryIO      = errors.New("persistent session registry I/O failed")
)

const maxRegistryEntryBytes = 4 << 20

var safePart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var accountRefPattern = regexp.MustCompile(`^acct_[a-f0-9]{20}$`)

type Entry struct {
	Provider     string   `json:"provider"`
	RuntimeScope string   `json:"runtime_scope"`
	Gateway      bool     `json:"gateway,omitempty"`
	AccountRef   string   `json:"account_ref,omitempty"`
	Socket       string   `json:"socket"`
	Session      string   `json:"session"`
	CWD          string   `json:"cwd,omitempty"`
	Label        string   `json:"label,omitempty"`
	ForwardArgs  []string `json:"forward_args,omitempty"`
	NativeID     string   `json:"native_id,omitempty"`
	// LaunchToken is the unguessable value handed to this pane's provider
	// process as AIH_LAUNCH_TOKEN. A hook that echoes it back is the only
	// proof that a native session belongs to this entry.
	LaunchToken string `json:"launch_token,omitempty"`
	// CurrentAccount* is the latest runtime account reported by an authenticated
	// account-switch event. AccountRef above stays the launch/pinned identity;
	// these fields describe which account is serving the session right now so
	// pull-based readers (statusline) and new title loops agree with push events.
	CurrentAccountRef      string `json:"current_account_ref,omitempty"`
	CurrentAccountID       string `json:"current_account_id,omitempty"`
	CurrentAccountProvider string `json:"current_account_provider,omitempty"`
	CurrentAccountAtMs     int64  `json:"current_account_at_ms,omitempty"`
	// NativeIDSource names the writer of NativeID: "hook" when this pane's own
	// provider process proved it through a hook event, "pane" when it came from
	// a live pane fact such as a Codex writer lock or the harness record.
	// A pane can switch sessions at any time, so this is rewritten on every
	// bind; it is never a launch-time constant.
	NativeIDSource string    `json:"native_id_source,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Secret         string    `json:"-"`
}

type Registry struct {
	dir string
	mu  sync.Mutex
}

func NewRegistry(runDir string) (*Registry, error) {
	if strings.TrimSpace(runDir) == "" || filepath.IsAbs(runDir) == false {
		return nil, ErrInvalidRegistry
	}
	return &Registry{dir: filepath.Join(runDir, "persistent-sessions")}, nil
}

func (registry *Registry) Write(ctx context.Context, entry Entry) error {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return ErrInvalidRegistry
	}
	now := time.Now().UTC()
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	}
	entry.UpdatedAt = now
	if !validEntry(entry) {
		return ErrInvalidRegistry
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if err := os.MkdirAll(registry.dir, 0o700); err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	path := registry.entryPath(entry.Socket, entry.Session)
	if path == "" {
		return ErrInvalidRegistry
	}
	payload, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	temporary, err := os.CreateTemp(registry.dir, ".session-*.tmp")
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	tempPath := temporary.Name()
	defer os.Remove(tempPath)
	if err := temporary.Chmod(0o600); err == nil {
		_, err = temporary.Write(append(payload, '\n'))
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	return nil
}

func (registry *Registry) List(ctx context.Context) ([]Entry, error) {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return nil, ErrInvalidRegistry
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	files, err := os.ReadDir(registry.dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Join(ErrRegistryIO, err)
	}
	entries := make([]Entry, 0, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		payload, readErr := regularnativefile.ReadLimited(filepath.Join(registry.dir, file.Name()), maxRegistryEntryBytes)
		if errors.Is(readErr, regularnativefile.ErrInvalid) || errors.Is(readErr, os.ErrNotExist) {
			continue // An oversized, replaced or expired entry cannot invalidate its peers.
		}
		if readErr != nil {
			return nil, errors.Join(ErrRegistryIO, readErr)
		}
		var entry Entry
		if json.Unmarshal(payload, &entry) != nil || !validEntry(entry) {
			continue
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// Get reads a single registry entry by exact (socket, session) without scanning
// every session file. Missing or invalid entries return (zero, false, nil).
func (registry *Registry) Get(ctx context.Context, socket, session string) (Entry, bool, error) {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return Entry{}, false, ErrInvalidRegistry
	}
	path := registry.entryPath(socket, session)
	if path == "" {
		return Entry{}, false, ErrInvalidRegistry
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	payload, err := regularnativefile.ReadLimited(path, maxRegistryEntryBytes)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, regularnativefile.ErrInvalid) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, errors.Join(ErrRegistryIO, err)
	}
	var entry Entry
	if json.Unmarshal(payload, &entry) != nil || !validEntry(entry) {
		return Entry{}, false, nil
	}
	if entry.Socket != socket || entry.Session != session {
		return Entry{}, false, nil
	}
	return entry, true, nil
}

func (registry *Registry) Remove(ctx context.Context, socket, session string) error {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return ErrInvalidRegistry
	}
	path := registry.entryPath(socket, session)
	if path == "" {
		return ErrInvalidRegistry
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.Join(ErrRegistryIO, err)
	}
	return nil
}

func (registry *Registry) entryPath(socket, session string) string {
	if !safePart.MatchString(socket) || !safePart.MatchString(session) {
		return ""
	}
	return filepath.Join(registry.dir, socket+"--"+session+".json")
}

var launchTokenPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

// BindNativeID merges a harness-verified native session id into an existing
// entry. The file is edited in place so the launch token, forward arguments
// and vendor camelCase spellings survive a later CLI refresh.
func (registry *Registry) BindNativeID(ctx context.Context, socket, session, nativeID string) error {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return ErrInvalidRegistry
	}
	path := registry.entryPath(socket, session)
	nativeID = strings.TrimSpace(nativeID)
	if path == "" || !validNativeSessionID(nativeID) {
		return ErrInvalidRegistry
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	return registry.mergeEntryFileLocked(path, func(doc map[string]any) bool {
		if entryText(doc["socket"]) != socket || entryText(doc["session"]) != session {
			return false
		}
		return setEntryNativeBinding(doc, nativeID, NativeIDSourcePane)
	})
}

func sameLaunchTokenProvider(entryProvider, hookProvider string) bool {
	if strings.EqualFold(strings.TrimSpace(entryProvider), strings.TrimSpace(hookProvider)) {
		return true
	}
	return providers.IsCodeBuddyFamilyProvider(entryProvider) && providers.IsCodeBuddyFamilyProvider(hookProvider)
}

// ProviderByLaunchToken returns the registered lowercase provider for the entry
// holding this launch token, or empty string when missing or invalid.
func (registry *Registry) ProviderByLaunchToken(ctx context.Context, token string) string {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return ""
	}
	token = strings.TrimSpace(token)
	if !launchTokenPattern.MatchString(token) {
		return ""
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	files, err := os.ReadDir(registry.dir)
	if err != nil {
		return ""
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(registry.dir, file.Name())
		raw, readErr := regularnativefile.ReadLimited(path, maxRegistryEntryBytes)
		if errors.Is(readErr, regularnativefile.ErrInvalid) || errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return ""
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil || doc == nil {
			continue
		}
		if entryText(doc["launch_token"]) == token {
			return strings.ToLower(entryText(doc["provider"]))
		}
	}
	return ""
}

// BindNativeIDByLaunchToken resolves the single entry whose provider process
// echoed this launch token in a hook event. Nothing is inferred from a project
// directory or from recency, so panes that share one CWD never swap identities.
func (registry *Registry) BindNativeIDByLaunchToken(
	ctx context.Context,
	provider, token, nativeID string,
) (bool, error) {
	return registry.BindNativeIDByLaunchTokenForCWD(ctx, provider, token, nativeID, "")
}

// BindNativeIDByLaunchTokenForCWD 与 BindNativeIDByLaunchToken 相同，但额外校验工作目录：
// Codex 的内部记忆整理/辅助线程会继承主进程的 AIH_LAUNCH_TOKEN，却在自己的目录
// （如 ~/.codex/memories）下触发 hook；若允许它们覆盖已有 native_id，面板状态栏会跳到
// 内部子会话 ID，并在内部会话失败退出（无 Stop hook）后永久显示 ⠋。
func (registry *Registry) BindNativeIDByLaunchTokenForCWD(
	ctx context.Context,
	provider, token, nativeID, cwd string,
) (bool, error) {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return false, ErrInvalidRegistry
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	token = strings.TrimSpace(token)
	nativeID = strings.TrimSpace(nativeID)
	if !safePart.MatchString(provider) || !launchTokenPattern.MatchString(token) || !validNativeSessionID(nativeID) {
		return false, ErrInvalidRegistry
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	files, err := os.ReadDir(registry.dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errors.Join(ErrRegistryIO, err)
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(registry.dir, file.Name())
		raw, readErr := regularnativefile.ReadLimited(path, maxRegistryEntryBytes)
		if errors.Is(readErr, regularnativefile.ErrInvalid) || errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return false, errors.Join(ErrRegistryIO, readErr)
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil || doc == nil {
			continue
		}
		if !sameLaunchTokenProvider(entryText(doc["provider"]), provider) ||
			entryText(doc["launch_token"]) != token {
			continue
		}
		trimmedCWD := strings.TrimSpace(cwd)
		if trimmedCWD != "" {
			existingNative := entryText(doc["native_id"])
			entryCWD := entryText(doc["cwd"])
			if existingNative != "" && existingNative != nativeID && entryCWD != "" &&
				filepath.Clean(entryCWD) != filepath.Clean(trimmedCWD) {
				return false, nil
			}
		}
		if setEntryNativeBinding(doc, nativeID, NativeIDSourceHook) {
			if writeErr := writeEntryFileLocked(path, doc); writeErr != nil {
				return false, writeErr
			}
		}
		return true, nil
	}
	return false, nil
}

// SetCurrentAccount records the verified current runtime account on an existing
// pane's entry without changing AccountRef, RuntimeScope or LaunchToken.
func (registry *Registry) SetCurrentAccount(ctx context.Context, socket, session, provider, accountRef, accountID string, atMs int64) (bool, error) {
	if registry == nil || ctx == nil || ctx.Err() != nil {
		return false, ErrInvalidRegistry
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	accountRef = strings.TrimSpace(accountRef)
	accountID = strings.TrimSpace(accountID)
	if !safePart.MatchString(provider) || !accountRefPattern.MatchString(accountRef) || !safePart.MatchString(accountID) || len(accountID) > 64 {
		return false, ErrInvalidRegistry
	}
	path := registry.entryPath(socket, session)
	if path == "" {
		return false, ErrInvalidRegistry
	}
	if atMs <= 0 {
		atMs = time.Now().UnixMilli()
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	applied := false
	mismatch := false
	err := registry.mergeEntryFileLocked(path, func(doc map[string]any) bool {
		if entryText(doc["socket"]) != socket || entryText(doc["session"]) != session {
			mismatch = true
			return false
		}
		if entryText(doc["current_account_ref"]) == accountRef &&
			entryText(doc["current_account_id"]) == accountID &&
			strings.ToLower(entryText(doc["current_account_provider"])) == provider &&
			hasPositiveTimestamp(doc["current_account_at_ms"]) {
			return false
		}
		doc["current_account_ref"] = accountRef
		doc["current_account_id"] = accountID
		doc["current_account_provider"] = provider
		doc["current_account_at_ms"] = atMs
		doc["updated_at"] = time.Now().UTC()
		applied = true
		return true
	})
	if err != nil {
		return false, err
	}
	if mismatch {
		return false, ErrInvalidRegistry
	}
	return applied, nil
}

func hasPositiveTimestamp(value any) bool {
	number, ok := value.(float64)
	return ok && number > 0
}

func (registry *Registry) mergeEntryFileLocked(path string, edit func(map[string]any) bool) error {
	raw, err := regularnativefile.ReadLimited(path, maxRegistryEntryBytes)
	if errors.Is(err, regularnativefile.ErrInvalid) || errors.Is(err, os.ErrNotExist) {
		return ErrInvalidRegistry
	}
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return ErrInvalidRegistry
	}
	if !edit(doc) {
		// A false return from edit means "nothing changed", not failure. Returning
		// ErrInvalidRegistry here made BindNativeID fail on idempotent calls and
		// pushed callers into full-entry Write() fallbacks that wiped launch_token.
		return nil
	}
	return writeEntryFileLocked(path, doc)
}

func writeEntryFileLocked(path string, doc map[string]any) error {
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".session-*.tmp")
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	tempPath := temporary.Name()
	defer os.Remove(tempPath)
	_, err = temporary.Write(append(payload, '\n'))
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return errors.Join(ErrRegistryIO, err)
	}
	return nil
}

// A native session id is a provider-issued opaque token. Never let a hook turn
// it into a path, a flag or a multi-line value.
func validNativeSessionID(value string) bool {
	if value == "" || len(value) > 512 {
		return false
	}
	for _, r := range value {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

// Keep whichever spelling the file already uses; older Node entries are
// camelCase and the Go launcher writes snake_case.
func setEntryNativeID(doc map[string]any, nativeID string) bool {
	for _, key := range []string{"native_id", "native_session_id", "nativeSessionId"} {
		if _, exists := doc[key]; exists {
			if entryText(doc[key]) == nativeID {
				return false
			}
			doc[key] = nativeID
			return true
		}
	}
	doc["native_id"] = nativeID
	return true
}

// A tmux pane can switch provider sessions (/clear, /resume, /new) at any
// time, so the id and its writer are rewritten together on every bind.
func setEntryNativeBinding(doc map[string]any, nativeID, source string) bool {
	changed := setEntryNativeID(doc, nativeID)
	if entryText(doc["native_id_source"]) != source {
		doc["native_id_source"] = source
		changed = true
	}
	return changed
}

// NativeIDSource values for Entry.NativeIDSource.
const (
	NativeIDSourceHook = "hook"
	NativeIDSourcePane = "pane"
)

func entryText(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func validEntry(entry Entry) bool {
	if entry.Provider == "" || !safePart.MatchString(entry.Provider) ||
		!safePart.MatchString(entry.Socket) || !safePart.MatchString(entry.Session) ||
		entry.CreatedAt.IsZero() || entry.UpdatedAt.IsZero() || entry.Secret != "" {
		return false
	}
	if entry.Gateway {
		return entry.RuntimeScope == "gateway" && entry.AccountRef == ""
	}
	return accountRefPattern.MatchString(entry.AccountRef) && entry.RuntimeScope == entry.AccountRef
}

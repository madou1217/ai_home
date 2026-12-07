package permissionbroker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// Effect is the deterministic outcome of policy or broker evaluation.
type Effect string

const (
	EffectAllow           Effect = "allow"
	EffectDeny            Effect = "deny"
	EffectRequireApproval Effect = "require_approval"
)

// ReasonCode identifies why a Policy or Broker reached a Decision.
type ReasonCode string

const (
	ReasonPathDenied              ReasonCode = "path_denied"
	ReasonPathAllowed             ReasonCode = "path_allowed"
	ReasonPathOutsideAllowlist    ReasonCode = "path_outside_allowlist"
	ReasonCommandDenied           ReasonCode = "command_denied"
	ReasonCommandAllowed          ReasonCode = "command_allowed"
	ReasonCommandRequiresApproval ReasonCode = "command_requires_approval"
	ReasonArgvDenied              ReasonCode = "argv_denied"
	ReasonEnvDenied               ReasonCode = "env_denied"
	ReasonEgressDenied            ReasonCode = "egress_denied"
	ReasonEgressAllowed           ReasonCode = "egress_allowed"
	ReasonResourceLimitExceeded   ReasonCode = "resource_limit_exceeded"
	ReasonDefaultAllow            ReasonCode = "default_allow"
	ReasonDefaultDeny             ReasonCode = "default_deny"
	ReasonDefaultRequireApproval  ReasonCode = "default_require_approval"
	ReasonInvalidRequest          ReasonCode = "invalid_request"
	ReasonGrantMatched            ReasonCode = "grant_matched"
	ReasonGrantRevoked            ReasonCode = "grant_revoked"
	ReasonHeadlessDenied          ReasonCode = "headless_denied"
)

// RequestKind categorizes the resource boundary being evaluated.
type RequestKind string

const (
	KindPath    RequestKind = "path"
	KindCommand RequestKind = "command"
	KindEgress  RequestKind = "egress"
)

// EgressRule authorizes HTTPS/TCP connections to a specific host (exact or
// leading "*.domain") and optional port list (defaults to 443 when empty).
type EgressRule struct {
	Host  string `json:"host"`
	Ports []int  `json:"ports,omitempty"`
}

// ResourceLimits caps execution resources enforced by the policy layer.
type ResourceLimits struct {
	MaxMemoryBytes int64         `json:"maxMemoryBytes,omitempty"`
	MaxPIDs        int           `json:"maxPids,omitempty"`
	MaxDuration    time.Duration `json:"maxDuration,omitempty"`
}

// Policy is a declarative, deterministic permission policy for workspace paths,
// commands/argv/environment keys, network egress, and resource ceilings.
type Policy struct {
	DefaultEffect          Effect         `json:"defaultEffect,omitempty"`
	PathDeny               []string       `json:"pathDeny,omitempty"`
	PathAllow              []string       `json:"pathAllow,omitempty"`
	CommandDeny            []string       `json:"commandDeny,omitempty"`
	CommandAllow           []string       `json:"commandAllow,omitempty"`
	CommandRequireApproval []string       `json:"commandRequireApproval,omitempty"`
	ArgvDeny               []string       `json:"argvDeny,omitempty"`
	EnvDeny                []string       `json:"envDeny,omitempty"`
	EnvAllow               []string       `json:"envAllow,omitempty"`
	EgressAllow            []EgressRule   `json:"egressAllow,omitempty"`
	Resources              ResourceLimits `json:"resources,omitempty"`
}

// Request describes one action to evaluate against a Policy and Broker.
// EnvKeys carries only variable names (never values) so secrets never enter
// policy evaluation or audit records.
type Request struct {
	WorkspaceID string        `json:"workspaceId,omitempty"`
	SessionID   string        `json:"sessionId,omitempty"`
	Actor       string        `json:"actor,omitempty"`
	Kind        RequestKind   `json:"kind"`
	Path        string        `json:"path,omitempty"`
	Command     string        `json:"command,omitempty"`
	Executable  string        `json:"executable,omitempty"`
	Args        []string      `json:"args,omitempty"`
	Cwd         string        `json:"cwd,omitempty"`
	EnvKeys     []string      `json:"envKeys,omitempty"`
	EgressHost  string        `json:"egressHost,omitempty"`
	EgressPort  int           `json:"egressPort,omitempty"`
	MemoryBytes int64         `json:"memoryBytes,omitempty"`
	PIDs        int           `json:"pids,omitempty"`
	Duration    time.Duration `json:"duration,omitempty"`
}

// Decision is the structured deterministic outcome of Policy.Evaluate.
type Decision struct {
	Effect  Effect     `json:"effect"`
	Reason  ReasonCode `json:"reason"`
	Rule    string     `json:"rule,omitempty"`
	Message string     `json:"message,omitempty"`
}

// DefaultPathDenyRules protects credential material and git hook/config files
// from unattended agent access or mutation.
var DefaultPathDenyRules = []string{
	".git/hooks",
	".git/hooks/**",
	".git/config",
	".env",
	".env.*",
	"*.pem",
	"*.key",
	"id_rsa",
	"id_ed25519",
}

// DefaultEnvDenyRules blocks dynamic-linker injection and credential variable
// passthrough by default.
var DefaultEnvDenyRules = []string{
	"LD_PRELOAD",
	"LD_LIBRARY_PATH",
	"DYLD_INSERT_LIBRARIES",
	"DYLD_LIBRARY_PATH",
	"DYLD_FRAMEWORK_PATH",
	"*_SECRET",
	"*_SECRET_*",
	"*_TOKEN",
	"*_API_KEY",
	"*_PRIVATE_KEY",
	"*_PASSWORD",
	"AWS_SECRET_ACCESS_KEY",
	"AWS_SESSION_TOKEN",
	"OPENAI_API_KEY",
	"ANTHROPIC_API_KEY",
	"GEMINI_API_KEY",
}

var defaultDestructiveCommandPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(^|[;&|]|\s)rm\s+(-[a-z]*[rf][a-z]*\s+)+`),
	regexp.MustCompile(`(^|[;&|]|\s)sudo(\s|$)`),
	regexp.MustCompile(`(^|[;&|]|\s)(shutdown|reboot|halt|poweroff)(\s|$)`),
	regexp.MustCompile(`(^|[;&|]|\s)mkfs(\.|\s|$)`),
	regexp.MustCompile(`(^|[;&|]|\s)dd\s+[^;|&]*of=`),
	regexp.MustCompile(`git\s+push(\s|$)`),
	regexp.MustCompile(`git\s+reset\s+--hard(\s|$)`),
	regexp.MustCompile(`git\s+clean\s+-[a-z]*[fd]`),
	regexp.MustCompile(`(curl|wget)[^|;]*\|\s*(sh|bash|zsh)(\s|$)`),
	regexp.MustCompile(`chmod\s+(-[a-zA-Z]+\s+)*777(\s|$)`),
}

// DefaultPolicy returns a conservative fail-closed baseline policy.
func DefaultPolicy() Policy {
	return Policy{
		DefaultEffect: EffectRequireApproval,
		PathDeny:      append([]string(nil), DefaultPathDenyRules...),
		CommandDeny: []string{
			"sudo",
			"mkfs",
			"shutdown",
			"reboot",
			"halt",
			"poweroff",
		},
		ArgvDeny: []string{
			"--no-preserve-root",
			"--privileged",
		},
		EnvDeny: append([]string(nil), DefaultEnvDenyRules...),
		Resources: ResourceLimits{
			MaxMemoryBytes: 4 << 30, // 4 GiB
			MaxPIDs:        256,
			MaxDuration:    30 * time.Minute,
		},
	}
}

// Evaluate deterministically evaluates req against Policy rules.
// Precedence: validation -> resource ceilings -> env rules -> path rules ->
// egress rules -> command/argv rules -> DefaultEffect. Explicit denies always
// take precedence over allow rules.
func (p Policy) Evaluate(req Request) Decision {
	if err := validatePolicyRequest(req); err != nil {
		return Decision{Effect: EffectDeny, Reason: ReasonInvalidRequest, Message: err.Error()}
	}

	if d, exceeded := p.evaluateResources(req); exceeded {
		return d
	}

	if d, denied := p.evaluateEnv(req.EnvKeys); denied {
		return d
	}

	if req.Kind == KindPath || strings.TrimSpace(req.Path) != "" {
		if d, decided := p.evaluatePath(req.Path); decided {
			// For non-path requests (KindCommand / KindEgress), a PathDeny must
			// still block immediately, but PathAllow must never bypass egress or
			// command deny/approval rules.
			if req.Kind == KindPath || d.Effect == EffectDeny {
				return d
			}
		}
	}

	if req.Kind == KindEgress || strings.TrimSpace(req.EgressHost) != "" {
		return p.evaluateEgress(req.EgressHost, req.EgressPort)
	}

	if req.Kind == KindCommand || strings.TrimSpace(req.Command) != "" || strings.TrimSpace(req.Executable) != "" {
		if d, decided := p.evaluateCommand(req); decided {
			return d
		}
	}

	return p.defaultDecision()
}

func validatePolicyRequest(req Request) error {
	for _, s := range []string{req.WorkspaceID, req.SessionID, req.Actor, req.Path, req.Command, req.Executable, req.Cwd, req.EgressHost} {
		if strings.ContainsRune(s, 0) {
			return fmt.Errorf("request field contains NUL byte")
		}
	}
	for _, a := range req.Args {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("request argument contains NUL byte")
		}
	}
	for _, k := range req.EnvKeys {
		if strings.ContainsRune(k, 0) || strings.ContainsRune(k, '=') {
			return fmt.Errorf("envKeys must contain variable names only")
		}
	}
	if req.Path != "" {
		if _, ok := normalizeWorkspacePath(req.Path); !ok {
			return fmt.Errorf("path escapes workspace boundary: %q", req.Path)
		}
	}
	if req.Cwd != "" {
		if _, ok := normalizeWorkspacePath(req.Cwd); !ok {
			return fmt.Errorf("cwd escapes workspace boundary: %q", req.Cwd)
		}
	}
	return nil
}

func (p Policy) evaluateResources(req Request) (Decision, bool) {
	if p.Resources.MaxMemoryBytes > 0 && req.MemoryBytes > p.Resources.MaxMemoryBytes {
		return Decision{
			Effect:  EffectDeny,
			Reason:  ReasonResourceLimitExceeded,
			Rule:    "resources.maxMemoryBytes",
			Message: fmt.Sprintf("requested memory %d exceeds ceiling %d", req.MemoryBytes, p.Resources.MaxMemoryBytes),
		}, true
	}
	if p.Resources.MaxPIDs > 0 && req.PIDs > p.Resources.MaxPIDs {
		return Decision{
			Effect:  EffectDeny,
			Reason:  ReasonResourceLimitExceeded,
			Rule:    "resources.maxPids",
			Message: fmt.Sprintf("requested pids %d exceeds ceiling %d", req.PIDs, p.Resources.MaxPIDs),
		}, true
	}
	if p.Resources.MaxDuration > 0 && req.Duration > p.Resources.MaxDuration {
		return Decision{
			Effect:  EffectDeny,
			Reason:  ReasonResourceLimitExceeded,
			Rule:    "resources.maxDuration",
			Message: fmt.Sprintf("requested duration %s exceeds ceiling %s", req.Duration, p.Resources.MaxDuration),
		}, true
	}
	return Decision{}, false
}

func (p Policy) evaluateEnv(keys []string) (Decision, bool) {
	for _, rawKey := range keys {
		key := strings.ToUpper(strings.TrimSpace(rawKey))
		if key == "" {
			continue
		}
		for _, rule := range p.EnvDeny {
			if matchGlobFold(rule, key) {
				return Decision{
					Effect:  EffectDeny,
					Reason:  ReasonEnvDenied,
					Rule:    rule,
					Message: fmt.Sprintf("environment variable %s denied by rule %s", key, rule),
				}, true
			}
		}
		if len(p.EnvAllow) > 0 {
			allowed := false
			for _, rule := range p.EnvAllow {
				if matchGlobFold(rule, key) {
					allowed = true
					break
				}
			}
			if !allowed {
				return Decision{
					Effect:  EffectDeny,
					Reason:  ReasonEnvDenied,
					Rule:    "envAllow",
					Message: fmt.Sprintf("environment variable %s is outside env allowlist", key),
				}, true
			}
		}
	}
	return Decision{}, false
}

func (p Policy) evaluatePath(raw string) (Decision, bool) {
	norm, ok := normalizeWorkspacePath(raw)
	if !ok {
		return Decision{Effect: EffectDeny, Reason: ReasonPathDenied, Message: "invalid workspace path"}, true
	}
	for _, rule := range p.PathDeny {
		if matchPathRule(rule, norm) {
			return Decision{
				Effect:  EffectDeny,
				Reason:  ReasonPathDenied,
				Rule:    rule,
				Message: fmt.Sprintf("path %q denied by rule %q", norm, rule),
			}, true
		}
	}
	if len(p.PathAllow) > 0 {
		for _, rule := range p.PathAllow {
			if matchPathRule(rule, norm) {
				return Decision{
					Effect:  EffectAllow,
					Reason:  ReasonPathAllowed,
					Rule:    rule,
					Message: fmt.Sprintf("path %q allowed by rule %q", norm, rule),
				}, true
			}
		}
		return Decision{
			Effect:  EffectDeny,
			Reason:  ReasonPathOutsideAllowlist,
			Rule:    "pathAllow",
			Message: fmt.Sprintf("path %q is outside configured path allowlist", norm),
		}, true
	}
	return Decision{}, false
}

func (p Policy) evaluateEgress(rawHost string, port int) Decision {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return Decision{Effect: EffectDeny, Reason: ReasonEgressDenied, Message: "empty egress host"}
	}
	if port == 0 {
		port = 443
	}
	if port < 1 || port > 65535 {
		return Decision{Effect: EffectDeny, Reason: ReasonEgressDenied, Message: fmt.Sprintf("invalid egress port %d", port)}
	}
	for _, rule := range p.EgressAllow {
		if !matchEgressHost(rule.Host, host) {
			continue
		}
		if matchEgressPort(rule.Ports, port) {
			return Decision{
				Effect:  EffectAllow,
				Reason:  ReasonEgressAllowed,
				Rule:    fmt.Sprintf("%s:%d", rule.Host, port),
				Message: fmt.Sprintf("egress %s:%d allowed by rule %s", host, port, rule.Host),
			}
		}
	}
	return Decision{
		Effect:  EffectDeny,
		Reason:  ReasonEgressDenied,
		Message: fmt.Sprintf("egress %s:%d is not in policy allowlist", host, port),
	}
}

func (p Policy) evaluateCommand(req Request) (Decision, bool) {
	fullCommand := buildCommandString(req)
	execBase := strings.ToLower(path.Base(strings.ReplaceAll(strings.TrimSpace(req.Executable), "\\", "/")))
	if execBase == "." || execBase == "/" {
		execBase = ""
	}
	if execBase == "" && fullCommand != "" {
		fields := strings.Fields(fullCommand)
		if len(fields) > 0 {
			execBase = strings.ToLower(path.Base(strings.ReplaceAll(fields[0], "\\", "/")))
		}
	}

	// Check command arguments for protected paths (e.g. "cat .env", "vi .git/hooks/pre-commit").
	for _, token := range extractCommandPathCandidates(req) {
		if norm, ok := normalizeWorkspacePath(token); ok && norm != "." {
			for _, rule := range p.PathDeny {
				if matchPathRule(rule, norm) {
					return Decision{
						Effect:  EffectDeny,
						Reason:  ReasonPathDenied,
						Rule:    rule,
						Message: fmt.Sprintf("command references protected path %q (rule %q)", norm, rule),
					}, true
				}
			}
		}
	}

	// Argv deny rules.
	allTokens := append([]string(nil), req.Args...)
	if fullCommand != "" {
		allTokens = append(allTokens, strings.Fields(fullCommand)...)
	}
	for _, rule := range p.ArgvDeny {
		needle := strings.ToLower(strings.TrimSpace(rule))
		if needle == "" {
			continue
		}
		for _, tok := range allTokens {
			if strings.ToLower(tok) == needle || matchGlobFold(needle, tok) {
				return Decision{
					Effect:  EffectDeny,
					Reason:  ReasonArgvDenied,
					Rule:    rule,
					Message: fmt.Sprintf("command argument denied by rule %q", rule),
				}, true
			}
		}
	}

	// Command deny rules.
	for _, rule := range p.CommandDeny {
		if matchCommandDenyRule(rule, execBase, fullCommand) {
			return Decision{
				Effect:  EffectDeny,
				Reason:  ReasonCommandDenied,
				Rule:    rule,
				Message: fmt.Sprintf("command denied by rule %q", rule),
			}, true
		}
	}

	// Command require-approval rules.
	for _, rule := range p.CommandRequireApproval {
		if matchCommandDenyRule(rule, execBase, fullCommand) {
			return Decision{
				Effect:  EffectRequireApproval,
				Reason:  ReasonCommandRequiresApproval,
				Rule:    rule,
				Message: fmt.Sprintf("command requires approval per rule %q", rule),
			}, true
		}
	}

	// Conservative destructive heuristic ALWAYS runs before CommandAllow so
	// broad allow rules cannot bypass destructive safeguards.
	lowerCmd := strings.ToLower(fullCommand)
	for _, pat := range defaultDestructiveCommandPatterns {
		if pat.MatchString(lowerCmd) {
			return Decision{
				Effect:  EffectRequireApproval,
				Reason:  ReasonCommandRequiresApproval,
				Rule:    "destructive_command_pattern",
				Message: "command matches destructive command pattern and requires approval",
			}, true
		}
	}

	// Strict command allow rules (rejects compound shell chaining/subshells).
	for _, rule := range p.CommandAllow {
		if matchCommandAllowRule(rule, execBase, fullCommand, req.Executable != "" && req.Command == "") {
			return Decision{
				Effect:  EffectAllow,
				Reason:  ReasonCommandAllowed,
				Rule:    rule,
				Message: fmt.Sprintf("command allowed by rule %q", rule),
			}, true
		}
	}

	return Decision{}, false
}

func (p Policy) defaultDecision() Decision {
	switch p.DefaultEffect {
	case EffectAllow:
		return Decision{Effect: EffectAllow, Reason: ReasonDefaultAllow, Message: "allowed by default policy"}
	case EffectDeny:
		return Decision{Effect: EffectDeny, Reason: ReasonDefaultDeny, Message: "denied by default policy"}
	default:
		return Decision{Effect: EffectRequireApproval, Reason: ReasonDefaultRequireApproval, Message: "approval required by default policy"}
	}
}

// SanitizeFingerprint returns a stable SHA-256 hex digest binding a grant to
// the exact canonical action without retaining secret environment values.
func SanitizeFingerprint(req Request) string {
	var b strings.Builder
	b.WriteString(string(req.Kind))
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(req.WorkspaceID))
	b.WriteByte(0)
	if norm, ok := normalizeWorkspacePath(req.Path); ok {
		b.WriteString(norm)
	}
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(req.Executable))
	b.WriteByte(0)
	for _, a := range req.Args {
		b.WriteString(a)
		b.WriteByte(0x1f)
	}
	b.WriteByte(0)
	b.WriteString(req.Command)
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(req.Cwd))
	b.WriteByte(0)
	b.WriteString(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.EgressHost), ".")))
	b.WriteByte(':')
	if req.EgressPort > 0 {
		b.WriteString(fmt.Sprintf("%d", req.EgressPort))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func normalizeWorkspacePath(raw string) (string, bool) {
	if strings.ContainsRune(raw, 0) {
		return "", false
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if cleaned == "" {
		return ".", true
	}
	// Reject POSIX absolute paths, Windows drive-letter/drive-relative paths
	// (e.g. "C:/secret", "C:secret"), and NTFS alternate data streams.
	if strings.HasPrefix(cleaned, "/") || strings.ContainsRune(cleaned, ':') {
		return "", false
	}
	cleaned = path.Clean(cleaned)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" {
		return ".", true
	}
	return cleaned, true
}

func matchPathRule(rule, normalizedPath string) bool {
	r := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(rule), "\\", "/"))
	r = strings.TrimPrefix(r, "./")
	r = strings.TrimPrefix(r, "/")
	if r == "" {
		return false
	}
	p := strings.ToLower(normalizedPath)
	if p == "" || p == "." {
		return r == "."
	}
	// Prefix directory match for "dir/**" or exact directory rule (e.g. ".git/hooks").
	if strings.HasSuffix(r, "/**") {
		prefix := strings.TrimSuffix(r, "/**")
		return p == prefix || strings.HasPrefix(p, prefix+"/")
	}
	if !strings.ContainsAny(r, "*?[") {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
		if !strings.Contains(r, "/") {
			// Basename / segment match (e.g. ".env", "id_rsa", "id_ed25519" anywhere in tree).
			for _, seg := range strings.Split(p, "/") {
				if seg == r {
					return true
				}
			}
		}
		return false
	}
	if strings.Contains(r, "/") {
		if ok, _ := path.Match(r, p); ok {
			return true
		}
		// Also test suffix path matches for multi-segment patterns.
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			if ok, _ := path.Match(r, strings.Join(parts[i:], "/")); ok {
				return true
			}
		}
		return false
	}
	// Single-segment glob (e.g. ".env.*", "*.pem", "*.key") matches basename or any segment.
	base := path.Base(p)
	if ok, _ := path.Match(r, base); ok {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if ok, _ := path.Match(r, seg); ok {
			return true
		}
	}
	return false
}

func matchGlobFold(pattern, value string) bool {
	pat := strings.ToLower(strings.TrimSpace(pattern))
	val := strings.ToLower(strings.TrimSpace(value))
	if pat == "" {
		return false
	}
	if pat == val {
		return true
	}
	ok, _ := path.Match(pat, val)
	return ok
}

func matchEgressHost(ruleHost, targetHost string) bool {
	r := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ruleHost), "."))
	if r == "" {
		return false
	}
	if strings.HasPrefix(r, "*.") {
		suffix := r[1:] // ".example.com"
		return len(targetHost) > len(suffix) && strings.HasSuffix(targetHost, suffix)
	}
	return r == targetHost
}

func matchEgressPort(ports []int, port int) bool {
	if len(ports) == 0 {
		return port == 443
	}
	for _, allowed := range ports {
		if allowed == port {
			return true
		}
	}
	return false
}

func matchCommandDenyRule(rule, execBase, fullCommand string) bool {
	r := strings.ToLower(strings.TrimSpace(rule))
	if r == "" {
		return false
	}
	if !strings.Contains(r, " ") {
		if execBase != "" && (execBase == r || matchGlobFold(r, execBase)) {
			return true
		}
		// Match command token inside compound shell strings (e.g. "foo && sudo bar").
		for _, tok := range splitShellWords(fullCommand) {
			base := strings.ToLower(path.Base(strings.ReplaceAll(tok, "\\", "/")))
			if base == r {
				return true
			}
		}
		return false
	}
	lowerFull := strings.ToLower(strings.TrimSpace(fullCommand))
	return lowerFull == r || strings.HasPrefix(lowerFull, r+" ") || strings.Contains(lowerFull, " "+r+" ") || strings.HasSuffix(lowerFull, " "+r)
}

func hasShellMetacharacters(s string) bool {
	return strings.ContainsAny(s, ";|&`<>()\r\n") || strings.Contains(s, "$(")
}

func matchCommandAllowRule(rule, execBase, fullCommand string, structured bool) bool {
	r := strings.ToLower(strings.TrimSpace(rule))
	if r == "" {
		return false
	}
	trimmedFull := strings.TrimSpace(fullCommand)
	// For shell command strings (not structured Executable+Args), never auto-allow
	// compound shell chaining, pipes, subshells, or redirections.
	if !structured && hasShellMetacharacters(trimmedFull) {
		return false
	}
	if !strings.Contains(r, " ") {
		if execBase != "" && (execBase == r || matchGlobFold(r, execBase)) {
			return true
		}
		fields := strings.Fields(trimmedFull)
		if len(fields) == 0 {
			return false
		}
		lead := strings.ToLower(path.Base(strings.ReplaceAll(fields[0], "\\", "/")))
		return lead == r || matchGlobFold(r, lead)
	}
	lowerFull := strings.ToLower(trimmedFull)
	return lowerFull == r || strings.HasPrefix(lowerFull, r+" ")
}

func buildCommandString(req Request) string {
	if strings.TrimSpace(req.Command) != "" {
		return strings.TrimSpace(req.Command)
	}
	if strings.TrimSpace(req.Executable) == "" {
		return ""
	}
	parts := append([]string{strings.TrimSpace(req.Executable)}, req.Args...)
	return strings.TrimSpace(strings.Join(parts, " "))
}

func splitShellWords(s string) []string {
	replacer := strings.NewReplacer(";", " ", "&&", " ", "||", " ", "|", " ", "\n", " ", "\t", " ")
	return strings.Fields(replacer.Replace(s))
}

func extractCommandPathCandidates(req Request) []string {
	out := make([]string, 0, len(req.Args)+4)
	for _, arg := range req.Args {
		out = append(out, trimShellQuotes(arg))
	}
	if req.Command != "" {
		for _, word := range splitShellWords(req.Command) {
			w := trimShellQuotes(word)
			if w == "" || strings.HasPrefix(w, "-") {
				continue
			}
			out = append(out, w)
		}
	}
	return out
}

func trimShellQuotes(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	if idx := strings.IndexByte(s, '='); idx > 0 && idx < len(s)-1 {
		return strings.Trim(s[idx+1:], `"'`)
	}
	return s
}

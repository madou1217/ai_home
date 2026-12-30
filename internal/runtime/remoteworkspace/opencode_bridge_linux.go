//go:build linux

package remoteworkspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
)

const (
	openCodeAuthorityPolicy  = "opencode-authority-http-v2"
	openCodeAuthorityMode    = "aih_authority_remote_v1"
	openCodeAuthorityName    = "aih_authority"
	openCodeAuthorityAction  = "aih_authority_exec"
	openCodeAuthorityRuntime = "a96b460eb050b92ae49ab6598d6652790870c8e211c325ad907f89ebd54ea184"
	openCodeExecOutputLimit  = 256 * 1024
	openCodeRequestLifetime  = 3 * time.Minute
)

// This is an application tool-admission policy for the audited runtime, not an
// OS sandbox. The existing private provider configuration remains trusted. No
// project, custom-agent, plugin or user permission layer is imported here.
func openCodeAuthorityConfig(root string) (string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || strings.ContainsAny(root, "*?[]{}\\\x00\r\n") {
		return "", errors.New("canonical non-pattern OpenCode authority root required")
	}
	// Native v2.4.3 uses plural agents/permissions and lower-case rule keys.
	rules := []map[string]string{{"action": "*", "resource": "*", "effect": "deny"}}
	// Fixed-runtime internal resources are cwd-relative. Last-match-wins denies
	// exclude absolute, parent and machine paths; external access stays denied.
	for _, action := range []string{"read", "edit"} {
		rules = append(rules, map[string]string{"action": action, "resource": "*", "effect": "allow"})
		for _, resource := range []string{"/*", "..", "../*", "*/../*", "*/..", "*:*"} {
			rules = append(rules, map[string]string{"action": action, "resource": resource, "effect": "deny"})
		}
	}
	rules = append(rules,
		map[string]string{"action": "external_directory", "resource": "*", "effect": "deny"},
		map[string]string{"action": openCodeAuthorityAction, "resource": "*", "effect": "ask"},
	)
	content, err := json.Marshal(map[string]any{
		"default_agent": openCodeAuthorityMode,
		"permissions":   []map[string]string{{"action": "*", "resource": "*", "effect": "deny"}},
		"agents":        map[string]any{openCodeAuthorityMode: map[string]any{"mode": "primary", "permissions": rules}},
	})
	return string(content), err
}

func validateOpenCodeAuthoritySources(home, configDir string) error {
	if configDir != filepath.Join(home, ".config", "opencode") {
		return errors.New("authority policy requires the dedicated default XDG OpenCode config directory")
	}
	// Managed settings follow config.content in the fixed runtime. Do not
	// silently allow an uninspected higher-precedence source or integrations.
	for _, dir := range []string{configDir, "/etc/opencode"} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) && dir == "/etc/opencode" {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			if dir == configDir && (e.Name() == "opencode.json" || e.Name() == "opencode.jsonc") {
				continue
			}
			return errors.New("unexpected OpenCode configuration source in the authority profile")
		}
	}
	for _, name := range []string{"opencode.json", "opencode.jsonc", ".opencode", ".claude", ".agents"} {
		if _, err := os.Lstat(filepath.Join(home, name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("unexpected account-level OpenCode policy source")
		}
	}
	return nil
}

type openCodeExecInput struct {
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
	Cwd        string   `json:"cwd"`
	PathArgs   []int    `json:"pathArgs"`
	TimeoutMS  int      `json:"timeoutMs,omitempty"`
}

type openCodeExecResult struct {
	JobID      string `json:"jobId,omitempty"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   *int64 `json:"exitCode,omitempty"`
	Signal     string `json:"signal,omitempty"`
	Incomplete bool   `json:"incomplete"`
	Error      string `json:"error,omitempty"`
}

func decodeOpenCodeJSON(raw []byte, out any) error {
	if len(raw) == 0 || len(raw) > 64*1024 {
		return errors.New("bounded JSON object required")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}

func openCodeExecSpec(root string, in openCodeExecInput) (ExecSpec, [32]byte, error) {
	var zero [32]byte
	if !safeOpenCodePart(in.Executable) || in.Executable == "." || in.Executable == ".." || strings.ContainsAny(in.Executable, "/\\\x00\r\n") || strings.TrimSpace(in.Executable) != in.Executable || len(in.Args) > 256 || len(in.PathArgs) > len(in.Args) || in.Args == nil || in.PathArgs == nil {
		return ExecSpec{}, zero, errors.New("bounded executable name and structured argv required")
	}

	if len(in.Cwd) > 4096 || !fs.ValidPath(in.Cwd) || strings.ContainsAny(in.Cwd, "\\\x00\r\n") {
		return ExecSpec{}, zero, errors.New("workspace-relative cwd required")
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 120000
	}
	if in.TimeoutMS < 1 || in.TimeoutMS > 120000 {
		return ExecSpec{}, zero, errors.New("invalid authority timeout")
	}
	spec := ExecSpec{Target: TargetAuthority, Cwd: filepath.Join(root, filepath.FromSlash(in.Cwd)), Executable: in.Executable, Args: append([]string{}, in.Args...), PathArgs: append([]int{}, in.PathArgs...), TimeoutMS: in.TimeoutMS}
	marked := make(map[int]bool)
	for _, i := range in.PathArgs {
		if i < 0 || i >= len(in.Args) || marked[i] || !fs.ValidPath(in.Args[i]) || strings.ContainsAny(in.Args[i], "\\\x00") {
			return ExecSpec{}, zero, errors.New("unique workspace-relative path argument indices required")
		}
		marked[i] = true
		spec.Args[i] = filepath.Join(root, filepath.FromSlash(in.Args[i]))
	}
	for _, arg := range in.Args {
		if len(arg) > 4096 || strings.ContainsRune(arg, 0) || strings.Contains(arg, root) {
			return ExecSpec{}, zero, errors.New("invalid or embedded agent-host path argument")
		}
	}
	// Reuse exact authority validation without dispatch. Never strip a basename
	// or wrap the command in a shell. Marked paths are relative to root, not cwd.
	if _, err := PrepareAuthority(root, spec); err != nil {
		return ExecSpec{}, zero, err
	}
	canonical, err := json.Marshal(in)
	if err != nil {
		return ExecSpec{}, zero, err
	}
	return spec, sha256.Sum256(canonical), nil
}

// One capability belongs to one real ACP session and one exclusively locked
// account/root/journal. The HTTP fields are defined in opencode_mcp_linux.go.
// No lock below is held across human callbacks, filesystem IO or authority RPC.
type openCodeAuthorityBridge struct {
	openCodeMCPTransport
	ctx                                 context.Context
	cancel                              context.CancelFunc
	workspace                           *NativeWorkspace
	root                                string
	store                               *openCodeSessionStore
	authorize                           func(context.Context, acpclient.PermissionRequest) (acpclient.PermissionDecision, error)
	mu                                  sync.Mutex
	sessionID                           string
	turn, executing, stopping, poisoned bool
	turnGeneration                      uint64
	turnContext                         context.Context
	permissionBusy                      bool
	callbacks                           sync.WaitGroup
	grant                               *[32]byte
}

func (b *openCodeAuthorityBridge) checkScope() error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	if err := b.workspace.Context().Err(); err != nil {
		return err
	}
	if err := b.store.checkProfile(); err != nil {
		return err
	}
	h := b.workspace.Terminals()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ownershipFailed || h.ownership != b.store.owner || h.root != b.root || h.workspace != b.store.owner.scope.Workspace || h.connectorID != b.store.owner.scope.Connector || h.rootIdentity != b.store.owner.scope.RootIdentity || h.journalIdentity != b.store.owner.scope.Journal {
		return errors.New("OpenCode authority ownership identity changed")
	}
	return nil
}

func (b *openCodeAuthorityBridge) bind(id string) error {
	if err := b.checkScope(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopping || b.sessionID != "" || !validOpenCodeSessionID(id) || b.store.record.SessionID != id {
		return errors.New("exact OpenCode session binding required")
	}
	b.sessionID = id
	return nil
}

func (b *openCodeAuthorityBridge) beginTurn(ctx context.Context) error {
	if ctx == nil || ctx.Err() != nil {
		return errors.New("live OpenCode turn context required")
	}
	if err := b.checkScope(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopping || b.poisoned || b.sessionID == "" || b.turn || b.executing || b.permissionBusy {
		return errors.New("OpenCode authority bridge is not settled")
	}
	if b.turnGeneration == ^uint64(0) {
		return errors.New("OpenCode turn generation exhausted")
	}
	b.turnGeneration++
	b.turn, b.grant, b.turnContext = true, nil, ctx
	return nil
}

func (b *openCodeAuthorityBridge) endTurn() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.turn, b.grant, b.turnContext = false, nil, nil
	if b.executing || b.permissionBusy || b.poisoned || b.stopping || b.ctx.Err() != nil {
		return errors.New("OpenCode authority call unresolved or policy rejected")
	}
	return nil
}

func (b *openCodeAuthorityBridge) reject() (acpclient.PermissionDecision, error) {
	b.mu.Lock()
	b.poisoned, b.grant = true, nil
	b.mu.Unlock()
	return acpclient.PermissionDecision{Cancelled: true}, nil
}

func (b *openCodeAuthorityBridge) Authorize(ctx context.Context, request acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
	if ctx == nil {
		return b.reject()
	}
	ctx, stop := scopedPTYContext(ctx, b.ctx)
	defer stop()
	b.mu.Lock()
	ready := !b.stopping && !b.poisoned && b.turn && !b.executing && !b.permissionBusy && b.grant == nil && b.sessionID != "" && request.SessionID == b.sessionID
	generation, turnContext := b.turnGeneration, b.turnContext
	if ready {
		b.permissionBusy = true
		b.callbacks.Add(1)
	}
	b.mu.Unlock()
	if ready && turnContext != nil {
		var stopTurn context.CancelFunc
		ctx, stopTurn = scopedPTYContext(ctx, turnContext)
		defer stopTurn()
	}
	if ready {
		defer func() { b.mu.Lock(); b.permissionBusy = false; b.mu.Unlock(); b.callbacks.Done() }()
	}
	// No Title fallback. Unknown/missing identity, local shell, CodeMode execute
	// and all non-authority permission requests are denied even after APPROVE.
	if !ready || request.ToolCall.Name != openCodeAuthorityAction || (request.ToolCall.Kind != "execute" && request.ToolCall.Kind != "other") || !validOpenCodeSessionID(request.ToolCall.ID) {
		return b.reject()
	}
	var in openCodeExecInput
	if decodeOpenCodeJSON(request.ToolCall.RawInput, &in) != nil {
		return b.reject()
	}
	_, digest, err := openCodeExecSpec(b.root, in)
	if err != nil || b.checkScope() != nil || b.authorize == nil {
		return b.reject()
	}
	decision, err := b.authorize(ctx, request)
	if err != nil || decision.Cancelled {
		return decision, err
	}
	allowed := false
	for _, option := range request.Options {
		if option.ID == decision.OptionID && option.Kind == "allow_once" {
			allowed = true
		}
	}
	if !allowed || ctx.Err() != nil {
		return b.reject()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopping || b.poisoned || !b.turn || b.executing || b.sessionID != request.SessionID || b.grant != nil || b.turnGeneration != generation {
		return acpclient.PermissionDecision{Cancelled: true}, nil
	}
	b.grant = &digest
	return decision, nil
}

func (b *openCodeAuthorityBridge) execute(ctx context.Context, raw json.RawMessage) (result openCodeExecResult) {
	result.Incomplete = true
	var in openCodeExecInput
	if decodeOpenCodeJSON(raw, &in) != nil {
		result.Error = "invalid structured authority input"
		return
	}
	spec, digest, err := openCodeExecSpec(b.root, in)
	if err != nil || b.checkScope() != nil {
		result.Error = "authority scope or structured input rejected"
		return
	}
	b.mu.Lock()
	if b.stopping || b.poisoned || !b.turn || b.executing || b.sessionID == "" || b.grant == nil || *b.grant != digest || ctx.Err() != nil || b.turnContext == nil || b.turnContext.Err() != nil {
		b.poisoned = true
		b.mu.Unlock()
		result.Error = "exact current-session human ACP grant required"
		return
	}
	b.executing, b.grant = true, nil
	turnContext := b.turnContext
	b.mu.Unlock()
	ctx, stopTurn := scopedPTYContext(ctx, turnContext)
	defer stopTurn()
	defer func() {
		b.mu.Lock()
		b.executing = false
		b.poisoned = b.poisoned || result.Incomplete
		b.mu.Unlock()
	}()
	// Start preserves the existing real host-side AuthorityApprove path when
	// required by the authority policy. The MCP bearer and ACP grant are not
	// authority approvals. This is the only dispatch; never a local fallback.
	h := b.workspace.Terminals()
	limit := int64(openCodeExecOutputLimit)
	id, err := h.Start(ctx, spec, &limit)
	if err != nil {
		result.Error = "authority start unconfirmed; ownership retained"
		return
	}
	result.JobID = id
	var stdout, stderr bytes.Buffer
	final := false
	err = h.Stream(ctx, id, func(frame JobFrame) error {
		for _, item := range []struct {
			dst  *bytes.Buffer
			data []byte
		}{{&stdout, frame.Stdout}, {&stderr, frame.Stderr}} {
			n := min(openCodeExecOutputLimit-stdout.Len()-stderr.Len(), len(item.data))
			if n > 0 {
				_, _ = item.dst.Write(item.data[:n])
			}
			if n != len(item.data) {
				result.Error = "authority output incomplete"
			}
		}
		if frame.Dropped {
			result.Error = "authority output incomplete"
		}
		if frame.Done {
			if frame.ExitCode < 0 || frame.ExitCode > 255 {
				return errors.New("invalid authority final")
			}
			code := frame.ExitCode
			result.ExitCode, result.Signal, final = &code, frame.Signal, true
		}
		return nil
	})
	// Always settle the exact owned job. Failed cancellation/termination never
	// forgets its journal entry; no new Start or guessed job identity is used.
	cleanup, stop := context.WithTimeout(context.Background(), 20*time.Second)
	releaseErr := h.Release(cleanup, id)
	stop()
	result.Stdout, result.Stderr = stdout.String(), stderr.String()
	if err != nil || releaseErr != nil || !final || ctx.Err() != nil {
		result.Error = "authority finalization unconfirmed; preserve ownership"
	}
	if !utf8.Valid(stdout.Bytes()) || !utf8.Valid(stderr.Bytes()) {
		result.Error = "authority output incomplete"
	}
	result.Incomplete = result.Error != ""
	return
}

func (b *openCodeAuthorityBridge) failed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.poisoned || b.executing || b.permissionBusy
}

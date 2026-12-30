//go:build linux

package remoteworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
	"golang.org/x/sys/unix"
)

type NativeOpenCodeConfig struct {
	Workspace, Mountpoint, AccountHome, Binary, ConfigDir string
	Model, Effort, Mode, ExecStateDir, ControllerID       string
	ResumeSession, RecoverJobs                            bool
	Approve                                               Approve
	Authorize                                             func(context.Context, acpclient.PermissionRequest) (acpclient.PermissionDecision, error)
	Output, Diagnostics                                   io.Writer
}

type openCodeAdapter struct{ cfg NativeOpenCodeConfig }

func normalizeOpenCodeConfig(cfg NativeOpenCodeConfig) (NativeOpenCodeConfig, error) {
	model, effort, err := normalizeOpenCodeModel(cfg.Model, cfg.Effort)
	if err != nil {
		return cfg, err
	}
	cfg.Model, cfg.Effort = model, effort
	if cfg.Mode != "" && cfg.Mode != openCodeAuthorityMode {
		return cfg, errors.New("native OpenCode requires the trusted authority primary mode")
	}
	cfg.Mode = openCodeAuthorityMode
	if cfg.ConfigDir == "" && cfg.AccountHome != "" {
		cfg.ConfigDir = filepath.Join(cfg.AccountHome, ".config", "opencode")
	}
	if cfg.Output == nil {
		cfg.Output = io.Discard
	}
	if cfg.Diagnostics == nil {
		cfg.Diagnostics = io.Discard
	}
	if cfg.ResumeSession && cfg.ControllerID == "" {
		return cfg, errors.New("OpenCode resume requires a controller UUID")
	}
	if cfg.ControllerID != "" && !validLaunchID(cfg.ControllerID) {
		return cfg, errors.New("OpenCode controller ID must be a canonical UUID")
	}
	return cfg, nil
}

func normalizeOpenCodeModel(model, effort string) (string, string, error) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	parts := strings.Split(model, "/")
	if len(parts) == 3 && effort == "" {
		effort, model = parts[2], parts[0]+"/"+parts[1]
		parts = parts[:2]
	}
	if len(parts) != 2 || !safeOpenCodePart(parts[0]) || !safeOpenCodePart(parts[1]) ||
		(effort != "" && !safeOpenCodePart(effort)) {
		return "", "", errors.New("OpenCode model must be provider/model with an optional /variant")
	}
	return model, effort, nil
}

func safeOpenCodePart(s string) bool {
	if s == "" || len(s) > 128 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') &&
			!(r >= '0' && r <= '9') && r != '.' && r != '_' && r != '-' && r != ':' && r != '+' && r != '@' {
			return false
		}
	}
	return true
}

func (a openCodeAdapter) Manifest() HarnessManifest {
	return HarnessManifest{
		ID:       "opencode",
		Protocol: "acp",
		Required: []HarnessFeature{FeatureFilesystem, FeatureWatch, FeatureExec, FeaturePTY},
	}
}

func (a openCodeAdapter) Preflight(ctx context.Context, mountpoint string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := normalizeOpenCodeConfig(a.cfg)
	if err != nil {
		return err
	}
	_, err = openCodePaths(cfg, mountpoint)
	return err
}

type openCodePathsResult struct {
	home, profile, configDir, authFile, binary  string
	runtimeDigest, runtimeVersion, configDigest string
}

func openCodePaths(cfg NativeOpenCodeConfig, mountpoint string) (openCodePathsResult, error) {
	var out openCodePathsResult
	if !filepath.IsAbs(mountpoint) || !filepath.IsAbs(cfg.AccountHome) ||
		!filepath.IsAbs(cfg.Binary) || !filepath.IsAbs(cfg.ExecStateDir) ||
		cfg.Workspace == "" || cfg.Model == "" || cfg.Approve == nil {
		return out, errors.New("explicit OpenCode binary, account projection, workspace, state and approval required")
	}
	home, err := filepath.EvalSymlinks(cfg.AccountHome)
	if err != nil || home != filepath.Clean(cfg.AccountHome) {
		return out, errors.New("canonical OpenCode account projection required")
	}
	root, err := filepath.EvalSymlinks(mountpoint)
	if err != nil {
		return out, err
	}
	root = filepath.Clean(root)
	if err = validateNoProjectOpenCodeConfig(root); err != nil {
		return out, err
	}
	state, err := filepath.EvalSymlinks(cfg.ExecStateDir)
	if err != nil || state != filepath.Clean(cfg.ExecStateDir) {
		return out, errors.New("canonical private OpenCode execution state required")
	}
	if err = privateProjection(home, root, state); err != nil {
		return out, err
	}
	if err = validateOpenCodeLocalDirectory(home, true); err != nil {
		return out, err
	}
	if err = validateExecStateOutsideAccount(state, home); err != nil {
		return out, err
	}
	profile := filepath.Join(home, ".local", "share", "opencode")
	profileInfo, err := os.Lstat(profile)
	if err != nil || !profileInfo.IsDir() || profileInfo.Mode()&os.ModeSymlink != 0 || profileInfo.Mode().Perm()&0022 != 0 {
		return out, errors.New("pre-authenticated OpenCode data profile required")
	}
	configDir, err := filepath.EvalSymlinks(cfg.ConfigDir)
	if err != nil || configDir != filepath.Clean(cfg.ConfigDir) {
		return out, errors.New("canonical OpenCode config directory required")
	}
	rel, relErr := filepath.Rel(home, configDir)
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		pathsOverlap(configDir, root) || pathsOverlap(configDir, state) || pathsOverlap(configDir, profile) {
		return out, errors.New("OpenCode config must remain inside the dedicated account projection")
	}
	configInfo, err := os.Lstat(configDir)
	if err != nil || !configInfo.IsDir() || configInfo.Mode()&os.ModeSymlink != 0 || configInfo.Mode().Perm()&0022 != 0 {
		return out, errors.New("OpenCode config directory required")
	}
	authFile := filepath.Join(profile, "auth.json")
	if err = validateOpenCodeAuthFile(authFile); err != nil {
		return out, err
	}
	binary, err := trustedStrictExecutable(cfg.Binary, false)
	if err != nil {
		return out, err
	}
	if pathsOverlap(binary, root) || pathsOverlap(binary, home) || pathsOverlap(binary, state) {
		return out, errors.New("OpenCode executable must be outside workspace, account and state")
	}
	runtimeDigest, err := openCodeRuntimeDigest(binary)
	if err != nil {
		return out, err
	}
	if runtimeDigest != openCodeAuthorityRuntime {
		return out, errors.New("native OpenCode authority policy requires the exact audited runtime digest before execution")
	}
	runtimeVersion, err := openCodeVersion(binary)
	if err != nil {
		return out, err
	}
	if runtimeVersion != "2.4.3" {
		return out, errors.New("native OpenCode authority policy requires the exact audited v2.4.3 runtime digest")
	}
	if err = validateOpenCodeAuthoritySources(home, configDir); err != nil {
		return out, err
	}
	if _, err = openCodeAuthorityConfig(root); err != nil {
		return out, err
	}
	configDigest, err := openCodeConfigDigest(configDir)
	if err != nil {
		return out, err
	}
	out = openCodePathsResult{
		home: home, profile: profile, configDir: configDir, authFile: authFile,
		binary: binary, runtimeDigest: runtimeDigest, runtimeVersion: runtimeVersion, configDigest: configDigest,
	}
	return out, nil
}

func openOpenCodeRegular(path string, maxSize int64, private bool) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	var fs unix.Statfs_t
	if err = unix.Fstat(fd, &st); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err = unix.Fstatfs(fd, &fs); err != nil {
		_ = file.Close()
		return nil, err
	}
	badFS := fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC ||
		fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size < 0 || st.Size > maxSize ||
		(st.Uid != 0 && st.Uid != uint32(os.Geteuid())) || st.Mode&0022 != 0 || badFS ||
		(private && (st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Mode&0077 != 0)) {
		_ = file.Close()
		return nil, errors.New("OpenCode profile file is not a safe private regular file")
	}
	return file, nil
}

// OpenCode ACP derives project settings from cwd. Reject config files in the
// workspace and every ancestor so a repository cannot silently activate a
// project plugin, MCP server, permission policy, custom agent or external root.
func validateNoProjectOpenCodeConfig(root string) error {
	for dir := root; ; dir = filepath.Dir(dir) {
		for _, name := range []string{
			"opencode.json", "opencode.jsonc",
			filepath.Join(providerroot.InstallDir("opencode"), "opencode.json"),
			filepath.Join(providerroot.InstallDir("opencode"), "opencode.jsonc"),
		} {
			path := filepath.Join(dir, name)
			if _, err := os.Lstat(path); err == nil {
				return fmt.Errorf("project OpenCode config is disabled: %s", path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		for _, name := range []string{"plugins", "mcp", "agents", "references", "integrations", "tools"} {
			path := filepath.Join(dir, providerroot.InstallDir("opencode"), name)
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("unsafe project OpenCode %s directory: %s", name, path)
			}
			entries, readErr := os.ReadDir(path)
			if readErr != nil {
				return readErr
			}
			if len(entries) != 0 {
				return fmt.Errorf("project OpenCode %s are disabled: %s", name, path)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return nil
}

func validateOpenCodeLocalDirectory(path string, private bool) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	var fs unix.Statfs_t
	if err = unix.Fstat(fd, &st); err != nil {
		return err
	}
	if err = unix.Fstatfs(fd, &fs); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 ||
		(private && st.Mode&0077 != 0) || fs.Type == unix.FUSE_SUPER_MAGIC ||
		fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return errors.New("OpenCode account profile must be private and on local storage")
	}
	return nil
}

func validateOpenCodeAuthFile(path string) error {
	file, err := openOpenCodeRegular(path, 1<<20, true)
	if err != nil {
		return errors.New("private pre-authenticated OpenCode auth.json required")
	}
	return file.Close()
}

func openCodeConfigDigest(configDir string) (string, error) {
	hash := sha256.New()
	for _, dir := range []string{configDir, "/etc/opencode"} {
		if err := hashOpenCodeConfigDir(hash, dir); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashOpenCodeConfigDir(hash io.Writer, dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("unsafe OpenCode config directory")
	}
	var dirStat unix.Stat_t
	if err = unix.Stat(dir, &dirStat); err != nil || (dirStat.Uid != 0 && dirStat.Uid != uint32(os.Geteuid())) || dirStat.Mode&0022 != 0 {
		return errors.New("OpenCode config directory owner or permissions are unsafe")
	}
	for _, child := range []string{"plugins", "mcp", "integrations", "agents", "references", "tools"} {
		childPath := filepath.Join(dir, child)
		childInfo, childErr := os.Lstat(childPath)
		if errors.Is(childErr, os.ErrNotExist) {
			continue
		}
		if childErr != nil || !childInfo.IsDir() || childInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe OpenCode %s directory", child)
		}
		entries, readErr := os.ReadDir(childPath)
		if readErr != nil {
			return readErr
		}
		if len(entries) != 0 {
			return fmt.Errorf("OpenCode %s integrations are disabled in the native authority profile", child)
		}
	}
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		path := filepath.Join(dir, name)
		fileInfo, statErr := os.Lstat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil || !fileInfo.Mode().IsRegular() || fileInfo.Mode()&os.ModeSymlink != 0 ||
			fileInfo.Mode().Perm()&0022 != 0 || fileInfo.Size() > 1<<20 {
			return errors.New("unsafe OpenCode configuration file")
		}
		file, readErr := openOpenCodeRegular(path, 1<<20, false)
		if readErr != nil {
			return readErr
		}
		data, readErr := io.ReadAll(io.LimitReader(file, (1<<20)+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil || len(data) > 1<<20 {
			return errors.Join(readErr, closeErr, errors.New("OpenCode config file exceeds size limit"))
		}
		clean, parseErr := stripOpenCodeJSONC(data)
		if parseErr != nil {
			return fmt.Errorf("parse OpenCode config %s: %w", name, parseErr)
		}
		var config map[string]json.RawMessage
		if parseErr = json.Unmarshal(clean, &config); parseErr != nil {
			return fmt.Errorf("parse OpenCode config %s: %w", name, parseErr)
		}
		// The native authority profile accepts only the pre-authorized provider
		// and model document, never an additional policy/agent/hook source.
		for key := range config {
			switch key {
			case "$schema", "provider", "providers", "model", "small_model", "enabled_providers", "disabled_providers":
			default:
				return errors.New("OpenCode authority config contains an unapproved settings key")
			}
		}
		for _, key := range []string{"plugin", "plugins", "mcp", "integration", "integrations", "wellknown", "wellKnown", "tools", "server", "permission", "permissions", "policies", "agents", "references", "worktree", "instructions", "skills", "shell", "experimental"} {
			if raw, ok := config[key]; ok && !openCodeJSONEmpty(raw) {
				return fmt.Errorf("OpenCode config key %q is not permitted in the native authority profile", key)
			}
		}
		_, _ = io.WriteString(hash, dir+"/"+name+"\x00")
		_, _ = hash.Write(data)
	}
	return nil
}

func openCodeJSONEmpty(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	case bool:
		return !v
	default:
		return false
	}
}

func stripOpenCodeJSONC(src []byte) ([]byte, error) {
	out := make([]byte, len(src))
	inString, escaped, lineComment, blockComment := false, false, false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if lineComment {
			if c == '\n' || c == '\r' {
				lineComment = false
				out[i] = c
			} else {
				out[i] = ' '
			}
			continue
		}
		if blockComment {
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				out[i], out[i+1] = ' ', ' '
				i++
				blockComment = false
			} else if c == '\n' || c == '\r' {
				out[i] = c
			} else {
				out[i] = ' '
			}
			continue
		}
		if inString {
			out[i] = c
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out[i] = c
			continue
		}
		if c == '/' && i+1 < len(src) {
			switch src[i+1] {
			case '/':
				out[i], out[i+1] = ' ', ' '
				i++
				lineComment = true
				continue
			case '*':
				out[i], out[i+1] = ' ', ' '
				i++
				blockComment = true
				continue
			}
		}
		out[i] = c
	}
	if inString || blockComment {
		return nil, errors.New("unterminated JSONC string or comment")
	}
	// OpenCode config accepts trailing commas. Remove them without touching
	// commas inside quoted strings.
	inString, escaped = false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c != ',' {
			continue
		}
		j := i + 1
		for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
			j++
		}
		if j < len(out) && (out[j] == '}' || out[j] == ']') {
			out[i] = ' '
		}
	}
	return out, nil
}

func (a openCodeAdapter) Start(ctx context.Context, w *NativeWorkspace) (HarnessHandle, error) {
	cfg, err := normalizeOpenCodeConfig(a.cfg)
	if err != nil {
		return nil, err
	}
	paths, err := openCodePaths(cfg, w.Root())
	if err != nil {
		return nil, err
	}
	if w.Terminals() == nil {
		return nil, errors.New("OpenCode requires the authority PTY host")
	}
	tmpDir, err := prepareOpenCodeTempDir(cfg.ExecStateDir)
	if err != nil {
		return nil, err
	}
	// Ephemeral sessions also exclusively own the private account/root. Only
	// persistent controllers publish a durable resume record.
	persistence, err := openOpenCodeSessionStore(
		w, cfg, paths.home, paths.profile, paths.configDir,
		paths.binary, paths.runtimeDigest, paths.runtimeVersion, paths.configDigest,
	)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	diagnostics := newOpenCodeDiagnostics(cfg.Diagnostics)
	bridge, err := newOpenCodeAuthorityBridge(lifetime, w, persistence, cfg.Authorize, diagnostics)
	if err != nil {
		cancel()
		return nil, errors.Join(err, persistence.Close())
	}
	launchAttempted := false
	fail := func(cause error, agent *acpclient.Session) (HarnessHandle, error) {
		cancel()
		bridgeErr := bridge.Close()
		var agentErr error
		if agent != nil {
			agentErr = agent.Close()
		}
		cause = errors.Join(cause, bridgeErr, agentErr, persistence.markDirty())
		if bridge.drained && agentErr == nil && (agent != nil || !launchAttempted) && openCodeTerminalHostSettled(w.Terminals()) {
			cause = errors.Join(cause, persistence.Close())
		}
		// UNKNOWN retains the account lock/root lease and dirty checkpoint.
		return nil, cause
	}
	files, err := acpclient.NewLocalWorkspaceHost(w.Root())
	if err != nil {
		return fail(err, nil)
	}
	overlay, err := openCodeAuthorityConfig(w.Root())
	if err != nil {
		return fail(err, nil)
	}
	launchAttempted = true
	agent, err := acpclient.Start(lifetime, acpclient.Config{
		Command:    paths.binary,
		Args:       []string{"acp"},
		Dir:        w.Root(),
		ProcessDir: paths.home,
		Env: []string{
			"HOME=" + paths.home,
			"XDG_CONFIG_HOME=" + filepath.Join(paths.home, ".config"),
			"XDG_DATA_HOME=" + filepath.Join(paths.home, ".local", "share"),
			"XDG_STATE_HOME=" + filepath.Join(paths.home, ".local", "state"),
			"XDG_CACHE_HOME=" + filepath.Join(paths.home, ".cache"),
			"OPENCODE_CONFIG_DIR=" + paths.configDir,
			"OPENCODE_CONFIG_CONTENT=" + overlay,
			"OPENCODE_CONFIG_PROJECT_DISABLE=1",
			"OPENCODE_DISABLE_CLAUDE_CODE=1",
			"OPENCODE_DISABLE_CLAUDE_CODE_PROMPT=1",
			"OPENCODE_DISABLE_AUTOUPDATE=1",
			"PATH=/usr/bin:/bin",
			"TMPDIR=" + tmpDir,
			"TMP=" + tmpDir,
			"TEMP=" + tmpDir,
			"LANG=C.UTF-8",
			"NO_PROXY=127.0.0.1,localhost,::1",
			"no_proxy=127.0.0.1,localhost,::1",
		},
		ExactEnvironment: true,
		Files:            files,
		// Fixed OpenCode has no ACP terminal/create consumer. Do not expose an
		// alternate execution route; only the session-gated structured HTTP tool.
		Terminals:   nil,
		McpServers:  []acp.McpServer{bridge.descriptor()},
		Permissions: bridge,
		Events: acpclient.FuncSink(func(eventCtx context.Context, event acpclient.Event) error {
			switch event.Kind {
			case acpclient.EventMessageDelta:
				_, writeErr := io.WriteString(cfg.Output, event.Text)
				return writeErr
			case acpclient.EventToolCall, acpclient.EventToolUpdate:
				diagnostics.toolEvent(event)
			case acpclient.EventNotice:
				if event.Notice != nil {
					_, _ = io.WriteString(cfg.Diagnostics, "\n[opencode] notice (details withheld)\n")
				}
			}
			return nil
		}),
		Model:          cfg.Model,
		Effort:         cfg.Effort,
		ModelOptionID:  "model",
		EffortOptionID: "effort",
		Mode:           cfg.Mode,
		ModeOptionID:   "mode",
		ResumeSessionID: func() string {
			if persistence != nil && cfg.ResumeSession {
				return persistence.record.SessionID
			}
			return ""
		}(),
		RequireSessionList:   persistence.persistent,
		RequireSessionResume: persistence.persistent,
		RequireSessionClose:  true,
		RequireModelMatch:    persistence != nil && cfg.ResumeSession,
		PreferResume:         cfg.ResumeSession,
		ClientName:           "aih-native-opencode",
		ClientVersion:        openCodeAuthorityPolicy,
		Handshake:            60 * time.Second,
	})
	if err != nil {
		// ACP Start hides its failed-handshake process handle/close result.
		// Never infer an original wait or erase this generation marker.
		// Runtime stderr can contain private headers/provider data; withhold it.
		cancel()
		return fail(errors.New("OpenCode ACP startup failed; details withheld and generation retained for owner inspection"), nil)
	}
	if !agent.CanClose() {
		cancel()
		return fail(errors.New("OpenCode ACP session/close is required"), agent)
	}
	if persistence != nil {
		if cfg.ResumeSession {
			err = persistence.confirmResume(agent.SessionID())
		} else {
			err = persistence.commitNew(agent.SessionID())
		}
		if err != nil {
			cancel()
			return fail(err, agent)
		}
	}
	if err = bridge.bind(agent.SessionID()); err != nil {
		return fail(err, agent)
	}
	diagnostics.bindSession(agent.SessionID())
	_, _ = io.WriteString(cfg.Diagnostics, "[opencode] authority policy v1; exact runtime, dedicated ACP mode and private MCP descriptor selected; effective tool behavior awaits actual validation\n")
	s := &openCodeSession{
		ctx: lifetime, cancel: cancel, agent: agent, terminals: w.Terminals(),
		persistence: persistence, bridge: bridge, diagnostics: diagnostics,
	}
	go func() {
		select {
		case <-lifetime.Done():
		case <-agent.ProcessDone():
			cancel()
		}
	}()
	return s, nil
}

type openCodeSession struct {
	ctx         context.Context
	cancel      context.CancelFunc
	agent       *acpclient.Session
	terminals   *AuthorityTerminalHost
	persistence *openCodeSessionStore
	bridge      *openCodeAuthorityBridge
	diagnostics *openCodeDiagnostics
	mu          sync.Mutex
	once        sync.Once
	closeErr    error
}

func (s *openCodeSession) Context() context.Context { return s.ctx }

func (s *openCodeSession) Prompt(ctx context.Context, prompt string) error {
	if ctx == nil || prompt == "" || len(prompt) > 128*1024 || strings.IndexByte(prompt, 0) >= 0 {
		return errors.New("bounded OpenCode prompt required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	s.diagnostics.beginTurn()
	defer s.diagnostics.endTurn()
	turn, stop := scopedPTYContext(ctx, s.ctx)
	defer stop()
	if s.persistence != nil {
		if err := s.persistence.begin(); err != nil {
			return err
		}
	}
	if err := s.bridge.beginTurn(turn); err != nil {
		return err
	}
	reason, err := s.agent.Prompt(turn, prompt)
	bridgeErr := s.bridge.endTurn()
	if err != nil {
		return errors.Join(errors.New("OpenCode ACP prompt failed; runtime details withheld"), bridgeErr)
	}
	if bridgeErr != nil {
		return bridgeErr
	}
	if reason != "end_turn" {
		return fmt.Errorf("OpenCode turn ended with stop reason %q", reason)
	}
	if err = turn.Err(); err != nil {
		return err
	}
	if !openCodeTerminalHostSettled(s.terminals) {
		return errors.New("OpenCode turn left authority terminal work unresolved")
	}
	if s.persistence != nil {
		if err = s.persistence.settle(); err != nil {
			return err
		}
	}
	return nil
}

func openCodeTerminalHostSettled(host *AuthorityTerminalHost) bool {
	if host == nil {
		return false
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return !host.ownershipFailed && len(host.pending) == 0 && len(host.terminals) == 0
}

func (s *openCodeSession) Close() error {
	s.once.Do(func() {
		s.bridge.stopAdmission()
		s.cancel()
		bridgeErr := s.bridge.Close()
		s.closeErr = errors.Join(s.closeErr, bridgeErr)
		if bridgeErr != nil || !s.bridge.drained {
			// Do not block forever on a prompt or callback after UNKNOWN drain.
			// The active marker and Closed=false survive even process exit.
			if s.agent != nil {
				s.closeErr = errors.Join(s.closeErr, s.agent.Close())
			}
			return
		}
		locked := s.mu.TryLock()
		if !locked && s.agent != nil {
			s.closeErr = errors.Join(s.closeErr, s.agent.Close())
		}
		deadline := time.Now().Add(5 * time.Second)
		for !locked && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			locked = s.mu.TryLock()
		}
		if !locked {
			s.closeErr = errors.Join(s.closeErr, errors.New("OpenCode prompt join UNKNOWN; retain authority generation"))
			return
		}
		defer s.mu.Unlock()
		if s.agent != nil {
			if bridgeErr != nil || !s.bridge.drained || !openCodeTerminalHostSettled(s.terminals) {
				closeErr := errors.New("OpenCode close found unresolved authority terminal work")
				if s.persistence != nil {
					closeErr = errors.Join(closeErr, s.persistence.markDirty())
				}
				s.closeErr = errors.Join(s.closeErr, closeErr)
			} else if s.agent.CanClose() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				closeErr := s.agent.CloseSession(ctx)
				cancel()
				if closeErr != nil {
					closeErr = errors.New("OpenCode ACP session close failed; runtime details withheld")
				}
				if closeErr != nil && s.persistence != nil {
					closeErr = errors.Join(closeErr, s.persistence.markDirty())
				}
				s.closeErr = errors.Join(s.closeErr, closeErr)
			} else {
				closeErr := errors.New("OpenCode session close capability disappeared")
				if s.persistence != nil {
					closeErr = errors.Join(closeErr, s.persistence.markDirty())
				}
				s.closeErr = errors.Join(s.closeErr, closeErr)
			}
			agentErr := s.agent.Close()
			s.closeErr = errors.Join(s.closeErr, agentErr)
		}
		if s.persistence != nil {
			if s.closeErr == nil && s.bridge.drained && openCodeTerminalHostSettled(s.terminals) {
				if s.bridge.failed() {
					s.closeErr = errors.Join(s.closeErr, s.persistence.markDirty())
				}
				// Closed confirms only the generation lifecycle, never clears Dirty
				// or promotes a failed/cancelled turn to resumable business success.
				if s.closeErr == nil {
					s.closeErr = errors.Join(s.closeErr, s.persistence.markClosed())
				}
				if s.closeErr == nil {
					s.closeErr = errors.Join(s.closeErr, s.persistence.Close())
				}
			} else {
				s.closeErr = errors.Join(s.closeErr, s.persistence.markDirty())
			}
		}
	})
	return s.closeErr
}

type OpenCodeSession struct {
	managed *ManagedHarness
	session *openCodeSession
	Watch   *remotefsmount.WatchStatus
}

func StartNativeOpenCode(ctx context.Context, client NativeClient, cfg NativeOpenCodeConfig) (*OpenCodeSession, error) {
	cfg, err := normalizeOpenCodeConfig(cfg)
	if err != nil {
		return nil, err
	}
	registry, err := NewHarnessRegistry(openCodeAdapter{cfg: cfg})
	if err != nil {
		return nil, err
	}
	managed, err := registry.Start(ctx, client, "opencode", NativeWorkspaceConfig{
		Workspace: cfg.Workspace, Mountpoint: cfg.Mountpoint, Approve: cfg.Approve,
		ExecStateDir: cfg.ExecStateDir, RecoverJobs: cfg.RecoverJobs,
	})
	if err != nil {
		return nil, err
	}
	session, ok := managed.Handle().(*openCodeSession)
	if !ok {
		return nil, errors.Join(errors.New("OpenCode adapter returned an unexpected handle"), managed.Close())
	}
	return &OpenCodeSession{managed: managed, session: session, Watch: managed.Workspace().WatchStatus()}, nil
}

func (s *OpenCodeSession) Prompt(ctx context.Context, prompt string) error {
	if s == nil || s.session == nil {
		return errors.New("OpenCode session unavailable")
	}
	return s.session.Prompt(ctx, prompt)
}

func (s *OpenCodeSession) Context() context.Context {
	if s == nil || s.session == nil {
		return context.Background()
	}
	return s.session.Context()
}

func (s *OpenCodeSession) Close() error {
	if s == nil || s.managed == nil {
		return nil
	}
	return s.managed.Close()
}

var _ HarnessAdapter = openCodeAdapter{}
var _ HarnessHandle = (*openCodeSession)(nil)

func openCodeVersion(binary string) (string, error) {
	// OpenCode initializes its XDG directories even for --version. Keep those
	// writes isolated from both the filesystem root and the real account home.
	home, err := os.MkdirTemp("", "aih-opencode-version-")
	if err != nil {
		return "", fmt.Errorf("create OpenCode version probe home: %w", err)
	}
	defer os.RemoveAll(home)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Dir = "/"
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=/usr/bin:/bin",
		"OPENCODE_CONFIG_PROJECT_DISABLE=1",
		"OPENCODE_DISABLE_AUTOUPDATE=1",
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("OpenCode --version probe: %w", err)
	}
	if len(output) == 0 || len(output) > 256 {
		return "", errors.New("invalid OpenCode version response")
	}
	fields := strings.Fields(string(output))
	if len(fields) == 0 {
		return "", errors.New("empty OpenCode version response")
	}
	version := strings.TrimPrefix(fields[len(fields)-1], "v")
	version = strings.SplitN(version, "+", 2)[0]
	if strings.Contains(version, "-") {
		return "", errors.New("OpenCode prerelease builds are not accepted for the audited ACP contract")
	}
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return "", errors.New("OpenCode 2.4.3 or newer is required for the audited ACP contract")
	}
	major, e1 := strconv.Atoi(parts[0])
	minor, e2 := strconv.Atoi(parts[1])
	patch, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil ||
		major < 2 || (major == 2 && minor < 4) || (major == 2 && minor == 4 && patch < 3) {
		return "", errors.New("OpenCode 2.4.3 or newer is required for the audited ACP contract")
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, patch), nil
}

func prepareOpenCodeTempDir(state string) (string, error) {
	path := filepath.Join(state, "opencode-tmp")
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return "", errors.New("OpenCode temporary directory must be canonical")
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	var fs unix.Statfs_t
	if err = unix.Fstat(fd, &st); err != nil {
		return "", err
	}
	if err = unix.Fstatfs(fd, &fs); err != nil {
		return "", err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 ||
		fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC ||
		fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return "", errors.New("OpenCode temporary directory must be private and local")
	}
	return path, nil
}

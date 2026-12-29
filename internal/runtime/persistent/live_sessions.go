package persistent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

// Keep the live format separate from ParseSessionList's legacy layouts. The
// launch command is only used to check ownership; never put it into a row.
var liveSessionFormat = strings.Join([]string{
	paneIdentityFormat, "#{session_attached}", "#{session_path}", "#{pane_title}",
	"#{window_name}", "#{pane_current_command}", "#{pane_current_path}",
	"#{window_activity}", "#{session_activity}", "#{socket_path}", "#{pane_start_command}",
}, sessionListSeparator)

// CollectLiveSessions is the attachable inventory, not the CLI/history/reaper
// inventory. Only a live AIH pane on this device and in this home gets a key.
// Registry entries are optional metadata, never proof of liveness or identity.
func (store *TmuxSessionStore) CollectLiveSessions(ctx context.Context) ([]SessionRow, error) {
	if store == nil || ctx == nil || !filepath.IsAbs(store.AIHomeDir) {
		return nil, errors.New("persistent session store 缺少绝对 home 路径")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	home, err := filepath.EvalSymlinks(store.AIHomeDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	runner := store.runner()
	command := store.liveCommand(ctx, runner)
	if command == "" {
		return nil, ctx.Err()
	}
	dir, sockets := store.liveSockets(ctx)
	var rows []SessionRow
	for _, socket := range sockets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		probe, cancel := context.WithTimeout(ctx, time.Second)
		output, _, code, err := runner.Run(probe, command, "-N", "-u", "-L", socket, "list-sessions", "-F", liveSessionFormat)
		cancel()
		if err != nil || code != 0 {
			continue
		}
		for line := range strings.SplitSeq(output, "\n") {
			f := strings.Split(strings.TrimSuffix(line, "\r"), sessionListSeparator)
			if len(f) != 11 || !filepath.IsAbs(f[9]) || filepath.Base(f[9]) != socket {
				continue
			}
			// Pin -S to the socket we enumerated, not just a matching basename.
			path := filepath.Clean(f[9])
			if dir != "" && path != filepath.Join(dir, socket) {
				path, err = filepath.EvalSymlinks(path)
				if err != nil || path != filepath.Join(dir, socket) {
					continue
				}
			}
			scope := host + "\x00" + home + "\x00" + path
			row, ok := parseLivePane(runner, command, scope, socket, f[0])
			if !ok {
				continue
			}
			if !bindLiveOwner(&row, home, f[10]) {
				continue
			}
			row.Pane.socketPath = path
			attached, err := strconv.Atoi(f[1])
			if err != nil || attached < 0 {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			readLiveMetadata(home, &row)
			row.Live = attached > 0
			row.StartPath, row.Path = strings.TrimSpace(f[2]), firstNonEmptyStr(f[6], f[2])
			row.Title, row.WindowName, row.Command = compactSingleLine(f[3]), compactSingleLine(f[4]), compactSingleLine(f[5])
			window, _ := strconv.ParseInt(f[7], 10, 64)
			session, _ := strconv.ParseInt(f[8], 10, 64)
			row.LastActivityAtMS = max(0, window) * 1000
			row.LastActiveAtMS = max(0, window, session) * 1000
			rows = append(rows, row)
		}
	}
	return rows, ctx.Err()
}

// A launchd service may not have the interactive CLI's Homebrew PATH.
// Resolve once for discovery and all subsequent operations on this pane.
func (store *TmuxSessionStore) liveCommand(ctx context.Context, runner TmuxRunner) string {
	if store.Runner != nil || osPlatform() == "windows" {
		command, _ := store.detectTmuxCommand(ctx, runner)
		return command
	}
	for _, candidate := range []string{"tmux", "/opt/homebrew/bin/tmux", "/usr/local/bin/tmux", "/usr/bin/tmux"} {
		if path, err := exec.LookPath(candidate); err == nil && filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}

// One non-recursive enumeration and one query per actual AIH socket. The
// provider-wide Go launcher can outlive its registry entry. Conversely, there
// may be thousands of projected accounts with no tmux server at all.
func (store *TmuxSessionStore) liveSockets(ctx context.Context) (string, []string) {
	var sockets []string
	dir := DefaultTmuxSocketDir(osPlatform(), os.Getuid())
	if dir == "" || store.Runner != nil {
		for _, target := range store.discoverTargets(ctx, store.readFlexibleRegistryEntries(ctx)) {
			sockets = append(sockets, target.socket)
		}
		return "", sockets
	}
	if root := os.Getenv("TMUX_TMPDIR"); root != "" {
		dir = filepath.Join(root, filepath.Base(dir))
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(dir) {
		return "", nil
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		name := f.Name()
		if !safePart.MatchString(name) || !strings.HasPrefix(name, "aih-") {
			continue
		}
		split := strings.LastIndexByte(name, '-')
		if !strings.HasPrefix(name, "aih-tmux-") && !accountRefPattern.MatchString(name[split+1:]) && name[split+1:] != gatewayRuntimeScope {
			continue
		}
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode()&os.ModeSocket != 0 {
			sockets = append(sockets, name)
		}
	}
	return dir, sockets
}

// Check the launcher's home, not just the socket namespace: -L is shared by
// all AIH homes of a Unix user. Never copy the first registry account on a
// provider-wide socket to another session (including an unregistered one).
func bindLiveOwner(row *SessionRow, home, launch string) bool {
	if provider, shared := strings.CutPrefix(row.Socket, "aih-tmux-"); shared {
		if provider == "" || !strings.HasPrefix(row.Name, "p-") {
			return false
		}
		_, args, ok := strings.Cut(launch, " '__tmux-pane' '")
		if !ok {
			return false
		}
		launched, _, ok := strings.Cut(args, "' '"+row.Socket+"' '"+row.Name+"' ")
		if !ok || !sameLiveHome(home, strings.ReplaceAll(launched, `'\''`, "'")) {
			return false
		}
		row.Provider = provider
	} else {
		// Native-terminal uses an argv launch on an account-specific -L socket.
		_, args, ok := strings.Cut(launch, " __native-terminal inner --home ")
		if !ok {
			return false
		}
		launched, args, ok := strings.Cut(args, " --envelope ")
		if !ok || !sameLiveHome(home, strings.Trim(launched, `"`)) {
			return false
		}
		parts := strings.Fields(args)
		if len(parts) < 5 || parts[1] != "--provider" || parts[3] != "--account-ref" || !safePart.MatchString(parts[2]) || !accountRefPattern.MatchString(parts[4]) {
			return false
		}
		socket, err := DeriveSocket(parts[2], parts[4])
		if err != nil || socket != row.Socket {
			return false
		}
		row.Provider, row.RuntimeScope, row.AccountRef = parts[2], parts[4], parts[4]
	}
	return true
}

func sameLiveHome(home, launched string) bool {
	if home == launched {
		return true
	}
	if !filepath.IsAbs(launched) {
		return false
	}
	canonical, err := filepath.EvalSymlinks(launched)
	return err == nil && canonical == home
}

// The Go tmux launcher writes created_at (RFC3339) before new-session. A
// later CLI binding rewrites it with the original whole session_created second.
// Native-terminal uses createdAt (Unix milliseconds). Never substitute update
// time or mtime, and never let a newer alias mask a conflicting creation time.
func matchesLiveCreation(row *SessionRow, created *time.Time, createdAt *int64) bool {
	var ms int64
	if created != nil {
		ms = created.UnixMilli()
	}
	if createdAt != nil {
		if created != nil && ms != *createdAt {
			return false
		}
		ms = *createdAt
	}
	// tmux truncates to seconds. Allow the existing two seconds of launch
	// latency, but no registration from a later second or an unknown epoch.
	paneSec := CreatedAtMillis(*row) / 1000
	return ms > 0 && paneSec > 0 && ms/1000 >= paneSec-2 && ms/1000 <= paneSec
}

// Consult only the exact live address. No registry scans, forward arguments,
// or account projections on the POSIX hot path. The Go launcher writes just
// before creating a session, and may update the entry long after it starts.
func readLiveMetadata(home string, row *SessionRow) {
	path := filepath.Join(home, "run", "persistent-sessions", row.Socket+"--"+row.Name+".json")
	data, err := regularnativefile.ReadLimited(path, maxRegistryEntryBytes)
	if err != nil {
		return
	}
	var meta struct {
		Provider, CLIName, Socket, Session, Label string
		Gateway                                   bool
		Scope                                     string     `json:"runtime_scope"`
		Account                                   string     `json:"account_ref"`
		CurrentAccountRef                         string     `json:"current_account_ref"`
		CurrentAccountID                          string     `json:"current_account_id"`
		CurrentAccountProvider                    string     `json:"current_account_provider"`
		ID                                        string     `json:"native_id"`
		SessionID                                 string     `json:"native_session_id"`
		IDSource                                  string     `json:"native_id_source"`
		Created                                   *time.Time `json:"created_at"`
		CreatedAt                                 *int64     `json:"createdAt"`
		PanePID                                   *int       `json:"pane_pid"`
		PanePIDCamel                              *int       `json:"panePid"`
		SupervisorPID                             *int       `json:"supervisorPid"`
		RuntimeScope, AccountRef, NativeSessionID string
	}
	if json.Unmarshal(data, &meta) != nil || meta.Socket != row.Socket || meta.Session != row.Name ||
		firstNonEmptyStr(meta.Provider, meta.CLIName) != row.Provider ||
		!matchesLiveCreation(row, meta.Created, meta.CreatedAt) {
		return
	}
	// A shared provider socket carries no account proof. Reject the entire
	// record (including its label and native ID) on any instance mismatch.
	for _, pid := range []*int{meta.PanePID, meta.PanePIDCamel, meta.SupervisorPID} {
		if pid != nil && (*pid <= 0 || *pid != row.PanePID) {
			return
		}
	}
	account := firstNonEmptyStr(meta.Account, meta.AccountRef)
	scope := firstNonEmptyStr(meta.Scope, meta.RuntimeScope)
	if (meta.CLIName != "" && meta.CLIName != row.Provider) ||
		(meta.AccountRef != "" && meta.AccountRef != account) ||
		(meta.RuntimeScope != "" && meta.RuntimeScope != scope) {
		return
	}
	if scope == "" && row.AccountRef != "" {
		// Only an account-specific launch already proved its scope via argv.
		scope = row.RuntimeScope
	}
	if meta.Gateway {
		if account != "" || scope != gatewayRuntimeScope {
			return
		}
	} else if !accountRefPattern.MatchString(account) || scope != account {
		return
	}
	if row.AccountRef != "" && row.AccountRef != account {
		return
	}
	row.RuntimeScope, row.AccountRef, row.LaunchAccountRef, row.Gateway = scope, account, account, meta.Gateway
	if currentRef := strings.TrimSpace(meta.CurrentAccountRef); accountRefPattern.MatchString(currentRef) {
		row.AccountRef = currentRef
		if currentID := strings.TrimSpace(meta.CurrentAccountID); currentID != "" {
			row.AccountID = currentID
		}
		if currentProvider := strings.ToLower(strings.TrimSpace(meta.CurrentAccountProvider)); currentProvider != "" && safePart.MatchString(currentProvider) {
			row.AccountProvider = currentProvider
		}
	}
	row.Label, row.NativeID = meta.Label, firstNonEmptyStr(meta.ID, meta.NativeSessionID, meta.SessionID)
	row.NativeIDHook = strings.EqualFold(strings.TrimSpace(meta.IDSource), NativeIDSourceHook)
}

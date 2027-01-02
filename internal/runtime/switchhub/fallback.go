package switchhub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

func decodeTmuxStartCommand(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
		var out strings.Builder
		for i := 0; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\' || s[i+1] == '$') {
				out.WriteByte(s[i+1])
				i++
				continue
			}
			out.WriteByte(s[i])
		}
		return out.String()
	}
	return strings.TrimSpace(raw)
}

// splitShellWords parses simple POSIX shell words (single/double quotes and
// backslash escapes) produced by pane start commands.
func splitShellWords(input string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inToken := false
	for i := 0; i < len(input); i++ {
		ch := input[i]
		switch ch {
		case ' ', '\t', '\n', '\r':
			if inToken {
				words = append(words, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'':
			inToken = true
			i++
			for i < len(input) && input[i] != '\'' {
				cur.WriteByte(input[i])
				i++
			}
			if i >= len(input) {
				return nil, errors.New("unterminated single quote")
			}
		case '"':
			inToken = true
			i++
			for i < len(input) && input[i] != '"' {
				if input[i] == '\\' && i+1 < len(input) &&
					(input[i+1] == '"' || input[i+1] == '\\' || input[i+1] == '$') {
					i++
				}
				cur.WriteByte(input[i])
				i++
			}
			if i >= len(input) {
				return nil, errors.New("unterminated double quote")
			}
		case '\\':
			inToken = true
			if i+1 < len(input) {
				i++
				cur.WriteByte(input[i])
			}
		default:
			inToken = true
			cur.WriteByte(ch)
		}
	}
	if inToken {
		words = append(words, cur.String())
	}
	return words, nil
}

func buildFallbackResumeCommand(origCmd, targetCLIID, provider, nativeID string) (string, error) {
	argv, err := splitShellWords(origCmd)
	if err != nil {
		return "", err
	}
	paneIdx := -1
	for i, tok := range argv {
		if tok == "__tmux-pane" {
			paneIdx = i
			break
		}
	}
	if paneIdx < 0 || paneIdx+4 >= len(argv) {
		return "", errors.New("原启动命令不是有效的 __tmux-pane 命令")
	}
	if strings.TrimSpace(targetCLIID) == "" {
		return "", errors.New("目标账号缺少数字账号编号，无法恢复切号")
	}
	prov := strings.ToLower(strings.TrimSpace(provider))
	var resumeArgs []string
	var separator string
	switch {
	case prov == "codebuddy" || prov == "codebuddycn":
		resumeArgs = []string{"--resume", nativeID}
		separator = "--"
	case prov == "agy":
		resumeArgs = []string{"--conversation", nativeID}
		separator = "--"
	case prov == "opencode":
		resumeArgs = []string{"--session", nativeID}
	default:
		return "", fmt.Errorf("provider %s 暂不支持切号恢复", provider)
	}

	head := append([]string(nil), argv[:paneIdx+5]...)
	full := append([]string(nil), head...)
	full = append(full, targetCLIID)
	if separator != "" {
		full = append(full, separator)
	}
	full = append(full, resumeArgs...)
	quoted := make([]string, 0, len(full))
	for _, tok := range full {
		quoted = append(quoted, shellQuote(tok))
	}
	cmdStr := strings.Join(quoted, " ")
	check := exec.Command("/bin/sh", "-n")
	check.Stdin = strings.NewReader(cmdStr)
	if out, checkErr := check.CombinedOutput(); checkErr != nil {
		return "", fmt.Errorf("启动命令语法检查失败: %v (%s)", checkErr, strings.TrimSpace(string(out)))
	}
	return cmdStr, nil
}

// RestartPaneWithAccount is the user-confirmed fallback when a pane does not
// have a live manual-switch proxy control server. It restarts only that pane's
// CLI via --resume (or agy --conversation) under the chosen account's own
// projection and keeps tmux session, outer attach client and native ID intact.
func RestartPaneWithAccount(
	ctx context.Context,
	home, socket, session, paneID string,
	panePID int,
	target AccountItem,
) error {
	nativeID := nativeIDFromRegistry(home, socket, session)
	if strings.TrimSpace(nativeID) == "" {
		return errors.New("无法确定当前会话的 native session id，拒绝重启以免丢失上下文")
	}
	listOut, listErr := runTmux(ctx, socket, "list-panes", "-t", "="+session, "-F", "#{pane_id}	#{pane_pid}	#{pane_start_command}")
	if listErr != nil || strings.TrimSpace(listOut) == "" {
		return errors.New("读取目标 pane 信息失败")
	}
	var chosenPaneID string
	var oldPID int
	var origRaw string
	for _, line := range strings.Split(listOut, "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		if paneID != "" && parts[0] != paneID {
			continue
		}
		pid := 0
		_, _ = fmt.Sscanf(parts[1], "%d", &pid)
		chosenPaneID, oldPID, origRaw = parts[0], pid, parts[2]
		break
	}
	if chosenPaneID == "" || oldPID <= 0 || panePID != oldPID {
		return errors.New("目标 pane 进程已变化，请刷新后重试")
	}
	origCmd := decodeTmuxStartCommand(origRaw)
	newCmd, err := buildFallbackResumeCommand(origCmd, target.CLIID, target.ProviderID, nativeID)
	if err != nil {
		return err
	}

	if strings.ToLower(strings.TrimSpace(target.ProviderID)) == "opencode" {
		// OpenCode free-limit migration rewrites --session at launch and kills
		// every live pane whose registry native_id equals the old limited id.
		// Resolve to the latest non-archived migrated session up front and clear
		// native_id in the restored registry so the new pane never matches its
		// own stopOpenCodePanesForSessions sweep.
		nativeID = resolveOpenCodeResumeSessionID(nativeID)
		newCmd, err = buildFallbackResumeCommand(origCmd, target.CLIID, target.ProviderID, nativeID)
		if err != nil {
			return err
		}
	}
	regPath := fmt.Sprintf("%s/run/persistent-sessions/%s--%s.json", strings.TrimRight(home, "/"), socket, session)
	regBytes, readErr := os.ReadFile(regPath)
	if readErr != nil {
		return errors.New("读取会话 registry 失败，拒绝重启")
	}
	receiptPath := regPath + ".exit"
	_, statErr := os.Stat(receiptPath)
	hasReceipt := statErr == nil
	origRom, _ := runTmux(ctx, socket, "show-options", "-p", "-t", chosenPaneID, "-v", "remain-on-exit")
	if strings.TrimSpace(origRom) == "" {
		origRom = "off"
	}

	// Snapshot direct child PIDs of this pane only (never touch siblings or server).
	childPIDs := directChildPIDs(oldPID)
	if _, err := runTmux(ctx, socket, "set-option", "-p", "-t", chosenPaneID, "remain-on-exit", "on"); err != nil {
		return err
	}
	defer runTmux(ctx, socket, "set-option", "-p", "-t", chosenPaneID, "remain-on-exit", origRom)

	if proc, pErr := os.FindProcess(oldPID); pErr == nil {
		_ = proc.Signal(syscall.SIGTERM)
	}
	waitPIDsGone(oldPID, childPIDs, 15*time.Second)
	for _, cpid := range childPIDs {
		if platform.ProcessAlive(cpid) {
			if proc, pErr := os.FindProcess(cpid); pErr == nil {
				_ = proc.Signal(syscall.SIGTERM)
			}
		}
	}
	waitChildPIDsGone(childPIDs, 6*time.Second)
	for _, pid := range append([]int{oldPID}, childPIDs...) {
		if platform.ProcessAlive(pid) {
			if proc, pErr := os.FindProcess(pid); pErr == nil {
				_ = proc.Kill()
			}
		}
	}
	// Wait until old pane process has truly exited its deferred cleanup
	// (registry.Remove / receipt unlink) before restoring files and respawning,
	// otherwise a late old-process Remove deletes the new pane's registry.
	waitPIDsGone(oldPID, childPIDs, 5*time.Second)
	waitChildPIDsGone(childPIDs, 5*time.Second)

	if strings.ToLower(strings.TrimSpace(target.ProviderID)) == "opencode" {
		regBytes = clearRegistryNativeIDJSON(regBytes)
	}
	tmpReg := regPath + ".restore.tmp"
	if err := os.WriteFile(tmpReg, regBytes, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpReg, regPath); err != nil {
		return err
	}
	if hasReceipt == nil || !strings.Contains(newCmd, "AIH_TMUX_EXEC=1") {
		// OpenTmuxReceipt rejects non-empty receipt files (size != 0).
		if err := writeEmptyReceipt(receiptPath); err != nil {
			return err
		}
	}

	if _, rErr := runTmux(ctx, socket, "respawn-pane", "-t", chosenPaneID, newCmd); rErr != nil {
		return fmt.Errorf("respawn-pane 失败: %w", rErr)
	}
	// Align displayed current account with chosen account immediately.
	registry, rErr := persistent.NewRegistry(fmt.Sprintf("%s/run", strings.TrimRight(home, "/")))
	if rErr == nil {
		_, _ = registry.SetCurrentAccount(ctx, socket, session, target.ProviderID, target.Ref, target.CLIID, time.Now().UnixMilli())
	}
	return nil
}

func writeEmptyReceipt(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	closeErr := f.Close()
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(path, 0o600)
}

func clearRegistryNativeIDJSON(raw []byte) []byte {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return raw
	}
	delete(doc, "native_id")
	delete(doc, "nativeId")
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
}

// resolveOpenCodeResumeSessionID follows aih:opencode:session-migration entries
// (written by repairOpenCodeLimitedSessions) to the newest non-archived target.
func resolveOpenCodeResumeSessionID(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return sid
	}
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		return sid
	}
	dbPath := filepath.Join(userHome, ".local", "share", "opencode", "opencode.db")
	if _, err := os.Stat(dbPath); err != nil {
		return sid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)")
	if err != nil {
		return sid
	}
	defer db.Close()

	cur := sid
	seen := map[string]bool{cur: true}
	for i := 0; i < 8; i++ {
		var next string
		err := db.QueryRowContext(ctx, "SELECT value FROM kv WHERE key = ?", "aih:opencode:session-migration:"+cur).Scan(&next)
		next = strings.TrimSpace(next)
		if err != nil || next == "" || seen[next] {
			break
		}
		cur = next
		seen[cur] = true
	}
	if cur == sid {
		return sid
	}
	var exists int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_v2 WHERE id = ? AND (time_archived IS NULL OR time_archived = 0)", cur).Scan(&exists); err == nil && exists > 0 {
		return cur
	}
	return sid
}

func nativeIDFromRegistry(home, socket, session string) string {
	registry, err := persistent.NewRegistry(fmt.Sprintf("%s/run", strings.TrimRight(home, "/")))
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	entry, found, err := registry.Get(ctx, socket, session)
	if err != nil || !found {
		return ""
	}
	return strings.TrimSpace(entry.NativeID)
}

func directChildPIDs(ppid int) []int {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	var ids []int
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		var p, pp int
		_, _ = fmt.Sscanf(fields[0], "%d", &p)
		_, _ = fmt.Sscanf(fields[1], "%d", &pp)
		if pp == ppid && p != ppid && p > 1 {
			ids = append(ids, p)
		}
	}
	return ids
}

func waitPIDsGone(panePID int, childPIDs []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !platform.ProcessAlive(panePID) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = childPIDs
}

func waitChildPIDsGone(childPIDs []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		any := false
		for _, pid := range childPIDs {
			if platform.ProcessAlive(pid) {
				any = true
				break
			}
		}
		if !any {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

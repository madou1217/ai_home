package sessioninventory

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

var nativePSLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(.*)$`)
var nativeAccountRefPattern = regexp.MustCompile("(?:^|\\s)AIH_PROVIDER_ACCOUNT_REF=(acct_[a-f0-9]{20})(?:\\s|$)")
var nativeInterpreterNames = map[string]bool{
	"node": true, "nodejs": true, "bun": true, "deno": true, "python": true, "python3": true,
}

type nativeCLIProcess struct {
	PID        int
	Provider   string
	AccountRef string
	AccountID  string
	CWD        string
}

type nativeProcessSnapshot struct {
	available    bool
	processes    []nativeCLIProcess
	chatBackends map[int]bool
}

// liveNativeCLIProcesses 枚举由 aih 启动、仍在运行的 Provider CLI 进程。
// cwd 与账号取宿主事实；tmux 管理的会话已有 tmux 行，这里跳过。
func liveNativeCLIProcesses(ctx context.Context, catalog *providers.Catalog) nativeProcessSnapshot {
	if goruntime.GOOS == "windows" {
		return nativeProcessSnapshot{}
	}
	knownBinary := make(map[string]bool)
	knownProvider := make(map[string]bool)
	binaryByProvider := make(map[string]string)
	for _, definition := range catalog.List() {
		if definition.CLI == nil {
			continue
		}
		providerID := strings.ToLower(strings.TrimSpace(definition.ID))
		binary := strings.ToLower(strings.TrimSpace(definition.CLI.BinaryName))
		if binary == "" {
			binary = providerID
		}
		if providerID == "" || binary == "" {
			continue
		}
		knownProvider[providerID] = true
		knownBinary[binary] = true
		binaryByProvider[providerID] = binary
	}
	if len(knownBinary) == 0 {
		return nativeProcessSnapshot{}
	}
	binaryFor := func(providerID string) string {
		normalized := strings.ToLower(strings.TrimSpace(providerID))
		if binary := binaryByProvider[normalized]; binary != "" {
			return binary
		}
		if codebuddyfamilystorage.IsFamilyProvider(normalized) {
			return "codebuddy"
		}
		return ""
	}
	output, err := exec.CommandContext(
		ctx, "ps", "ww", "-U", strconv.Itoa(os.Getuid()), "-o", "pid=,ppid=,command=",
	).Output()
	if err != nil {
		return nativeProcessSnapshot{}
	}
	byPID := make(map[int]nativeProcessInfo)
	processes := make([]nativeProcessInfo, 0, 256)
	for line := range strings.SplitSeq(string(output), "\n") {
		matches := nativePSLine.FindStringSubmatch(line)
		if len(matches) != 4 {
			continue
		}
		pid, pidErr := strconv.Atoi(matches[1])
		ppid, ppidErr := strconv.Atoi(matches[2])
		if pidErr != nil || ppidErr != nil || pid <= 0 {
			continue
		}
		info := nativeProcessInfo{pid: pid, ppid: ppid, command: strings.TrimSpace(matches[3])}
		byPID[pid] = info
		processes = append(processes, info)
	}
	// A successful scan with no interactive candidates is different from a
	// missing or unusable ps. Hooks from headless jobs are not terminal PIDs.
	if _, ok := byPID[os.Getpid()]; !ok {
		return nativeProcessSnapshot{}
	}
	candidates := make([]nativeCLIProcess, 0, 16)
	candidatePIDs := make([]int, 0, 16)
	snapshot := nativeProcessSnapshot{available: true, chatBackends: make(map[int]bool)}
	for _, process := range processes {
		args := strings.Fields(process.command)
		if len(args) == 0 {
			continue
		}
		binary, execIndex := nativeProviderBinaryFromArgs(args, knownBinary)
		if binary == "codex" && execIndex == 0 && len(args) > 1 && args[1] == "app-server" &&
			isChatCodexBackend(args[2:], byPID[process.ppid].command) {
			snapshot.chatBackends[process.pid] = true
		}
		if binary == "" || nativeCLIHeadless(args[execIndex+1:]) {
			continue
		}
		// tmux pane 里的进程由 tmux 行承载。父链中途先遇到 aih-go codex
		// 就会 break，不能只看紧邻父进程是否 __tmux-pane。
		if nativeProcessInsideTmuxPane(process, byPID) {
			continue
		}
		providerID := ""
		accountToken := ""
		nativeManaged := false
		current := process
		for depth := 0; depth < 8; depth++ {
			parent, found := byPID[current.ppid]
			if !found {
				break
			}
			if nativeAIHCommand(parent.command) {
				// tmux 里的 Provider 进程已经由 tmux 行承载；再当成原生进程
				// 会按 cwd 猜一个 NativeID，和 tmux 行抢同一个会话或造出
				// 幽灵行。原生行只收没有 pane 的直启进程。
				if strings.Contains(parent.command, "__native-terminal") ||
					strings.Contains(parent.command, "__tmux-pane") {
					nativeManaged = true
					break
				}
				providerID, accountToken = nativeProviderFromAIHCommand(parent.command, knownProvider)
				if providerID != "" {
					break
				}
			}
			current = parent
		}
		if nativeManaged || providerID == "" {
			continue
		}
		if binaryFor(providerID) != binary {
			continue
		}
		accountRef := ""
		accountID := ""
		switch {
		case strings.HasPrefix(accountToken, "acct_"):
			accountRef = accountToken
		case providercli.IsNumericAccountToken(accountToken):
			accountID = accountToken
		}
		candidates = append(candidates, nativeCLIProcess{
			PID:        process.pid,
			Provider:   providerID,
			AccountRef: accountRef,
			AccountID:  accountID,
		})
		candidatePIDs = append(candidatePIDs, process.pid)
	}
	if len(candidates) == 0 {
		return snapshot
	}
	workingDirs := nativeProcessWorkingDirs(ctx, candidatePIDs)
	candidates, snapshot.available = verifyProcessAccounts(ctx, candidates, byPID)
	if len(candidates) == 0 {
		return snapshot
	}
	result := make([]nativeCLIProcess, 0, len(candidates))
	for _, candidate := range candidates {
		cwd := NormalizeProjectPath(workingDirs[candidate.PID])
		if cwd == "" {
			continue
		}
		candidate.CWD = cwd
		result = append(result, candidate)
	}
	snapshot.processes = result
	// A usable ps with no candidates is authoritative. If there were real
	// candidates but no cwd could be read, preserve the hook fallback.
	snapshot.available = len(result) > 0
	return snapshot
}

// Only request environment data for confirmed direct CLI processes. Keep
// prompts and environment text out of each other's parsers; ignore changed
// parents or commands rather than attaching an account from a reused PID.
func verifyProcessAccounts(ctx context.Context, candidates []nativeCLIProcess, byPID map[int]nativeProcessInfo) ([]nativeCLIProcess, bool) {
	pids := make([]string, 0, len(candidates))
	pending := make(map[int]nativeCLIProcess, len(candidates))
	for _, candidate := range candidates {
		pids = append(pids, strconv.Itoa(candidate.PID))
		pending[candidate.PID] = candidate
	}
	output, err := exec.CommandContext(ctx, "ps", "eww", "-p", strings.Join(pids, ","), "-o", "pid=,ppid=,command=").Output()
	withEnv := err == nil
	if !withEnv {
		// ps returns a failure code both for vanished PIDs and when environment
		// inspection is unsupported. Recheck argv only, including our own PID
		// so a successful empty candidate set is distinguishable from failure.
		pids = append(pids, strconv.Itoa(os.Getpid()))
		output, err = exec.CommandContext(ctx, "ps", "ww", "-p", strings.Join(pids, ","), "-o", "pid=,ppid=,command=").Output()
		if err != nil {
			return nil, false
		}
	}
	verified := candidates[:0]
	available := false
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := nativePSLine.FindStringSubmatch(line)
		if len(fields) != 4 {
			continue
		}
		pid, _ := strconv.Atoi(fields[1])
		if pid == os.Getpid() {
			available = true
			continue
		}
		candidate, found := pending[pid]
		if !found {
			continue
		}
		delete(pending, pid)
		available = true
		prev := byPID[pid]
		if fields[2] != strconv.Itoa(prev.ppid) {
			continue
		}
		// ps may omit the environment. An unchanged command still confirms the
		// process, but offers no additional evidence about its account.
		if fields[3] != prev.command {
			env, ok := strings.CutPrefix(fields[3], prev.command+" ")
			if !ok || !withEnv {
				continue
			}
			if matches := nativeAccountRefPattern.FindStringSubmatch(env); len(matches) == 2 {
				candidate.AccountRef = matches[1]
			}
		}
		verified = append(verified, candidate)
	}
	return verified, available
}

// A stdio child of the Go HTTP server is a chat worker, not a terminal.
// The per-terminal __codex-local-app-server bridge is a different parent.
func isChatCodexBackend(args []string, parent string) bool {
	fields := strings.Fields(parent)
	if len(fields) == 0 || nativeBinaryBase(fields[0]) != "aih-server" || (len(fields) > 1 && fields[1] == "__codex-local-app-server") {
		return false
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--listen" {
			return args[i+1] == "stdio://"
		}
	}
	return false
}

func nativeProviderBinaryFromArgs(args []string, known map[string]bool) (string, int) {
	if len(args) == 0 {
		return "", 0
	}
	execIndex := 0
	base := nativeBinaryBase(args[0])
	if nativeInterpreterNames[base] && len(args) > 1 {
		execIndex = 1
		base = nativeBinaryBase(args[1])
	}
	if known[base] {
		return base, execIndex
	}
	return "", 0
}

func nativeBinaryBase(value string) string {
	text := strings.ToLower(strings.TrimSpace(value))
	text = strings.TrimRight(text, "/")
	if text == "" {
		return ""
	}
	text = filepath.Base(text)
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".js", ".cjs", ".mjs"} {
		text = strings.TrimSuffix(text, suffix)
	}
	return text
}

// nativeCLIHeadless 排除一次性打印/服务式子命令，避免尾随进程被当成交互会话。
func nativeCLIHeadless(args []string) bool {
	firstPositional := ""
	for _, argument := range args {
		normalized := strings.ToLower(strings.TrimSpace(argument))
		if normalized == "-p" || normalized == "--print" || normalized == "--prompt" {
			return true
		}
		if strings.HasPrefix(normalized, "-") || firstPositional != "" {
			continue
		}
		firstPositional = normalized
	}
	switch firstPositional {
	case "exec", "app-server", "mcp", "apply", "completion", "proto":
		return true
	default:
		return false
	}
}

type nativeProcessInfo struct {
	pid     int
	ppid    int
	command string
}

// nativeProcessInsideTmuxPane 沿父链确认进程是否由 aih 的 tmux pane 承载。
func nativeProcessInsideTmuxPane(process nativeProcessInfo, byPID map[int]nativeProcessInfo) bool {
	current := process
	for depth := 0; depth < 12; depth++ {
		if strings.Contains(current.command, "__tmux-pane") {
			return true
		}
		parent, found := byPID[current.ppid]
		if !found {
			return false
		}
		current = parent
	}
	return false
}

func nativeAIHCommand(command string) bool {
	args := strings.Fields(command)
	if len(args) == 0 {
		return false
	}
	switch nativeBinaryBase(args[0]) {
	case "aih", "aih-go":
		return true
	default:
		return false
	}
}

// nativeProviderFromAIHCommand 从 aih/aih-go 启动命令解析 provider 与账号位。
// 返回账号 token 是为了让 ss 能显示 #24，而不是把所有原生行都写成 "-"。
func nativeProviderFromAIHCommand(command string, known map[string]bool) (string, string) {
	args := strings.Fields(command)
	if len(args) < 2 {
		return "", ""
	}
	for index := 1; index < len(args); index++ {
		argument := strings.TrimSpace(args[index])
		if argument == "--provider" && index+1 < len(args) {
			return strings.ToLower(strings.TrimSpace(args[index+1])), ""
		}
		if strings.HasPrefix(argument, "--provider=") {
			return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(argument, "--provider="))), ""
		}
		if strings.HasPrefix(argument, "-") {
			continue
		}
		normalized := strings.ToLower(argument)
		// Codex 原生 CLI 的内部入口：codex 二进制由 aih-go 以这个动词拉起，
		// 进程名不会再出现 aih codex，必须在这里认领。
		if normalized == "__codex-default-cli" || normalized == "__codex-cli" {
			return "codex", ""
		}
		if known[normalized] {
			account := ""
			if index+1 < len(args) {
				next := strings.TrimSpace(args[index+1])
				if providercli.IsNumericAccountToken(next) || strings.HasPrefix(next, "acct_") {
					account = next
				}
			}
			return normalized, account
		}
		if providercli.IsNumericAccountToken(normalized) || strings.HasPrefix(normalized, "acct_") {
			continue
		}
		return "", ""
	}
	return "", ""
}

// nativeProcessWorkingDirs 用一次 lsof 读取所有候选进程的 cwd；Linux 优先
// /proc，lsof 缺失时再回退。
func nativeProcessWorkingDirs(ctx context.Context, pids []int) map[int]string {
	result := make(map[int]string, len(pids))
	if len(pids) == 0 {
		return result
	}
	if goruntime.GOOS == "linux" {
		for _, pid := range pids {
			if target, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd")); err == nil {
				result[pid] = target
			}
		}
		if len(result) == len(pids) {
			return result
		}
	}
	quoted := make([]string, 0, len(pids))
	for _, pid := range pids {
		quoted = append(quoted, strconv.Itoa(pid))
	}
	output, _ := exec.CommandContext(
		ctx, "lsof", "-a", "-d", "cwd", "-nP", "-F", "pn", "-p", strings.Join(quoted, ","),
	).Output()
	currentPID := 0
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			if pid, err := strconv.Atoi(strings.TrimSpace(line[1:])); err == nil {
				currentPID = pid
			}
		case 'n':
			if currentPID > 0 {
				if _, exists := result[currentPID]; !exists {
					result[currentPID] = strings.TrimSpace(line[1:])
				}
			}
		}
	}
	return result
}

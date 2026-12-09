package apps

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/hostexec"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/runtime/updateproxy"
)

const (
	// disableAutoUpdaterEnv disables built-in CLI background self-updaters
	// (CodeBuddy / Claude) during managed toolkit installs and version probes.
	disableAutoUpdaterEnv = "DISABLE_AUTOUPDATER"
	// minCodeBuddyNativeBinaryBytes flags truncated native Mach-O/ELF binaries
	// left behind by interrupted downloads (healthy binary is ~160 MiB).
	minCodeBuddyNativeBinaryBytes = 1 << 20
	machOCodeSignTimeout          = 10 * time.Second
)

// cliInstallBackoffs defines exponential backoff waits between retry attempts
// when a CLI install/update fails or produces a corrupt binary (3 total tries).
var cliInstallBackoffs = []time.Duration{
	2 * time.Second,
	5 * time.Second,
}

var cliInstallUnsetXDGKeys = []string{
	"XDG_BIN_HOME",
	"XDG_DATA_HOME",
	"XDG_CONFIG_HOME",
	"XDG_STATE_HOME",
	"XDG_CACHE_HOME",
}

func isCodeBuddyFamilyCLI(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
		return true
	default:
		return false
	}
}

func isRealHostExecutor(execImpl environment.Executor) bool {
	if execImpl == nil {
		return true
	}
	switch execImpl.(type) {
	case hostexec.Executor, *hostexec.Executor:
		return true
	default:
		return false
	}
}

// planExecOptionsForTarget builds execution options for a lifecycle plan.
// For CLI targets it pins HOME to the resolved host home, clears inherited XDG
// redirections (so official installers never land in a caller's fake/projected
// XDG directory), and sets DISABLE_AUTOUPDATER=1.
func planExecOptionsForTarget(timeout time.Duration, target *InstallTarget, opts Options, baseEnv, planEnv map[string]string) environment.ExecOptions {
	merged := mergePlanEnv(baseEnv, planEnv)
	unset := updateproxy.UnsetForTask(merged)
	if target != nil && target.Kind == "cli" {
		if merged == nil {
			merged = map[string]string{}
		}
		if resolvePlatform(opts) != platformWindows {
			if hostHome := ResolveHostHome(opts); hostHome != "" {
				merged["HOME"] = hostHome
			}
		}
		merged[disableAutoUpdaterEnv] = "1"
		for _, key := range cliInstallUnsetXDGKeys {
			delete(merged, key)
			unset = appendUniqueEnvKey(unset, key)
		}
	}
	return environment.ExecOptions{
		Timeout:  timeout,
		Env:      merged,
		UnsetEnv: unset,
	}
}

func appendUniqueEnvKey(keys []string, key string) []string {
	for _, existing := range keys {
		if strings.EqualFold(existing, key) {
			return keys
		}
	}
	return append(keys, key)
}

func envWithDisableAutoUpdater(base map[string]string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	out[disableAutoUpdaterEnv] = "1"
	return out
}

// prepareSharedCLIBinaryInstall cleans unsafe pre-existing symlink indirection
// and corrupt/partial version directories before running CodeBuddy's official
// installer (or before retrying a failed attempt). No backup/rollback is kept.
func prepareSharedCLIBinaryInstall(ctx context.Context, target *InstallTarget, plan LifecyclePlan, opts Options) {
	if target == nil || target.Kind != "cli" || target.Action == "uninstall" {
		return
	}
	if !isCodeBuddyFamilyCLI(target.Provider) || resolvePlatform(opts) == platformWindows {
		return
	}
	if opts.InstallMethod != "official" && !strings.Contains(plan.ID, "_official") {
		return
	}
	home := ResolveHostHome(opts)
	if home == "" {
		return
	}
	// Remove ~/.local/bin/codebuddy ONLY when it is a symlink so upstream
	// install.sh cannot write through a stale symlink into an older version
	// file in-place (which corrupts Mach-O pages under macOS AMFI).
	linkPath := filepath.Join(home, ".local", "bin", "codebuddy")
	if info, err := os.Lstat(linkPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(linkPath)
	}
	// Remove obviously truncated or signature-broken version directories left
	// behind by an interrupted download so the retry installs cleanly.
	versionsDir := filepath.Join(home, ".local", "share", "codebuddy", "versions")
	entries, err := os.ReadDir(versionsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		verDir := filepath.Join(versionsDir, entry.Name())
		binPath := filepath.Join(verDir, "codebuddy")
		info, statErr := os.Stat(binPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				_ = os.RemoveAll(verDir)
			}
			continue
		}
		if info.IsDir() {
			continue
		}
		if info.Size() < minCodeBuddyNativeBinaryBytes && !isScriptFile(binPath) {
			_ = os.RemoveAll(verDir)
			continue
		}
		if resolvePlatform(opts) == platformMacOS && runtime.GOOS == "darwin" && isMachOFile(binPath) {
			if verifyMachOCodeSign(ctx, binPath) != nil {
				_ = os.RemoveAll(verDir)
			}
		}
	}
}

func isScriptFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [2]byte
	n, _ := f.Read(buf[:])
	return n == 2 && buf[0] == '#' && buf[1] == '!'
}

// isMachOFile checks the first 4 bytes for 32/64-bit or universal Mach-O magic.
func isMachOFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	if n, err := f.Read(hdr[:]); err != nil || n < 4 {
		return false
	}
	magic := binary.BigEndian.Uint32(hdr[:])
	switch magic {
	case 0xfeedface, 0xcefaedfe, // MH_MAGIC, MH_CIGAM
		0xfeedfacf, 0xcffaedfe, // MH_MAGIC_64, MH_CIGAM_64
		0xcafebabe, 0xbebafeca: // FAT_MAGIC, FAT_CIGAM
		return true
	default:
		return false
	}
}

func verifyMachOCodeSign(ctx context.Context, resolvedPath string) error {
	if runtime.GOOS != "darwin" || !isMachOFile(resolvedPath) {
		return nil
	}
	verifyCtx, cancel := context.WithTimeout(ctx, machOCodeSignTimeout)
	defer cancel()
	out, err := exec.CommandContext(verifyCtx, "codesign", "--verify", "--strict", resolvedPath).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("codesign 校验失败（%s）: %w", detail, err)
		}
		return fmt.Errorf("codesign 校验失败: %w", err)
	}
	return nil
}

// verifyInstalledCLIBinary verifies that an installed/updated CLI binary is
// intact (symlink resolves, non-empty, valid macOS Mach-O signature) and
// actually runs cleanly (--version exits 0 with a valid version when real).
func verifyInstalledCLIBinary(ctx context.Context, target *InstallTarget, selectedPath string, opts Options) error {
	if target == nil || target.Kind != "cli" || target.Action == "uninstall" {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(selectedPath)
	if err != nil {
		return fmt.Errorf("所选 %s CLI 路径失效（悬空链接或文件不存在）: %s (%v)", target.Provider, selectedPath, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return fmt.Errorf("所选 %s CLI 文件无效或为空: %s", target.Provider, resolved)
	}
	if resolvePlatform(opts) == platformMacOS && runtime.GOOS == "darwin" {
		if sigErr := verifyMachOCodeSign(ctx, resolved); sigErr != nil {
			return fmt.Errorf("所选 %s CLI 代码签名校验失败（文件可能下载残缺或损坏）: %s (%v)", target.Provider, resolved, sigErr)
		}
	}
	requireVersion := target.Provider == "codex" || isCodeBuddyFamilyCLI(target.Provider) || isRealHostExecutor(opts.Executor)
	if requireVersion {
		if probeCLILifecycleVersion(ctx, selectedPath, opts) == "" {
			return fmt.Errorf("所选来源的 %s CLI 无法正常运行（版本探测失败）: %s", target.Provider, selectedPath)
		}
	}
	return nil
}

func shouldRetryCLILifecyclePlan(ctx context.Context, target *InstallTarget, errMsg string) bool {
	if target == nil || target.Kind != "cli" || target.Action == "uninstall" {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if strings.TrimSpace(errMsg) == "" {
		return false
	}
	lower := strings.ToLower(errMsg)
	nonRetryable := []string{
		strings.ToLower(ErrEgressUnsupported.Error()),
		"不支持任务期代理",
		"选定的安装路径已不存在或归属已改变",
		"应用安装来源已更改",
		"需要 node ",
		"context canceled",
	}
	for _, needle := range nonRetryable {
		if strings.Contains(lower, needle) {
			return false
		}
	}
	return true
}

func sleepForCLIRetry(ctx context.Context, delay time.Duration, sleepFn func(context.Context, time.Duration) error) error {
	if delay <= 0 {
		if ctx != nil {
			return ctx.Err()
		}
		return nil
	}
	if sleepFn != nil {
		return sleepFn(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryBackoffSchedule(opts Options) []time.Duration {
	if !isRealHostExecutor(opts.Executor) && opts.Sleep == nil && opts.VerifyRetries <= 1 {
		// Unit tests with stubExecutor + VerifyRetries=1 expect fast failure
		// unless they explicitly supply a Sleep hook to test backoff retries.
		return nil
	}
	if !isRealHostExecutor(opts.Executor) && opts.Sleep == nil {
		// Stub executors without custom Sleep should still run without blocking
		// seconds of wall-clock time.
		return []time.Duration{0, 0}
	}
	return cliInstallBackoffs
}

func (m *JobManager) executePlanWithBackoff(
	ctx context.Context,
	target *InstallTarget,
	plan LifecyclePlan,
	opts Options,
	onAttempt func(attempt AttemptView, ok bool),
	onRetry func(attemptNum, totalAttempts int, delay time.Duration, errMsg string),
) (AttemptView, *JobResultView, bool) {
	backoffs := retryBackoffSchedule(opts)
	totalAttempts := 1 + len(backoffs)
	var lastAttempt AttemptView
	for attemptIdx := 0; attemptIdx < totalAttempts; attemptIdx++ {
		if err := ctx.Err(); err != nil {
			if lastAttempt.Error == "" {
				lastAttempt = AttemptView{ID: plan.ID, Label: plan.Label, Error: err.Error()}
			}
			return lastAttempt, nil, false
		}
		attempt, resultView, ok := m.executeSinglePlanAttempt(ctx, target, plan, opts, attemptIdx > 0)
		lastAttempt = attempt
		if ok {
			if onAttempt != nil {
				onAttempt(attempt, true)
			}
			return attempt, resultView, true
		}
		if onAttempt != nil {
			onAttempt(attempt, false)
		}
		if attemptIdx >= len(backoffs) || !shouldRetryCLILifecyclePlan(ctx, target, attempt.Error) {
			return attempt, nil, false
		}
		delay := backoffs[attemptIdx]
		if onRetry != nil {
			onRetry(attemptIdx+2, totalAttempts, delay, attempt.Error)
		}
		if sleepErr := sleepForCLIRetry(ctx, delay, opts.Sleep); sleepErr != nil {
			if errors.Is(sleepErr, context.Canceled) || errors.Is(sleepErr, context.DeadlineExceeded) {
				lastAttempt.Error = sleepErr.Error()
			}
			return lastAttempt, nil, false
		}
	}
	return lastAttempt, nil, false
}

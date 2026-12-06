//go:build windows

package workspaceconnector

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const windowsNativeIsolationLauncher = "windows-job-object"

func windowsSystemRoot() (string, error) {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if root == "" {
		root = strings.TrimSpace(os.Getenv("WINDIR"))
	}
	if root == "" {
		return "", errors.New("Windows SystemRoot is unavailable")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsAbs(resolved) {
		return "", errors.New("Windows SystemRoot cannot be resolved")
	}
	return resolved, nil
}

func windowsTrustedToolDirs() ([]string, error) {
	sysRoot, err := windowsSystemRoot()
	if err != nil {
		return nil, err
	}
	candidates := []string{
		filepath.Join(sysRoot, "System32"),
		filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0"),
		sysRoot,
	}
	if pf := strings.TrimSpace(os.Getenv("ProgramFiles")); pf != "" {
		candidates = append(candidates,
			filepath.Join(pf, "Git", "cmd"),
			filepath.Join(pf, "Git", "usr", "bin"),
		)
	}
	dirs := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		resolved, evalErr := filepath.EvalSymlinks(candidate)
		if evalErr != nil || !filepath.IsAbs(resolved) {
			continue
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil || !info.IsDir() {
			continue
		}
		key := strings.ToLower(resolved)
		if !seen[key] {
			seen[key] = true
			dirs = append(dirs, resolved)
		}
	}
	if len(dirs) == 0 {
		return nil, errors.New("no trusted Windows system tool directories available")
	}
	return dirs, nil
}

func trustedSandboxBinary(path string) bool {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.EqualFold(resolved, filepath.Clean(path)) {
		return false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	dirs, err := windowsTrustedToolDirs()
	if err != nil {
		return false
	}
	for _, dir := range dirs {
		if within(dir, resolved) {
			return true
		}
	}
	return false
}

func windowsSandboxLauncher() (string, error) {
	if _, err := windowsTrustedToolDirs(); err != nil {
		return "", err
	}
	// Verify that Job Object creation and UI/process limits work in the
	// current Windows session before advertising native isolation support.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return "", errors.Join(errors.New("Windows Job Object isolation unavailable"), err)
	}
	defer windows.CloseHandle(job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = commandJobProcessLimit
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return "", errors.Join(errors.New("Windows Job Object process limits unavailable"), err)
	}
	if err = applyCommandJobUIRestrictions(job); err != nil {
		return "", errors.Join(errors.New("Windows Job Object UI restrictions unavailable"), err)
	}
	return windowsNativeIsolationLauncher, nil
}

func resolveWindowsIsolatedExecutable(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\x00") {
		return "", errors.New("structured Windows executable name required")
	}
	fileName := name
	if !strings.HasSuffix(strings.ToLower(fileName), ".exe") {
		fileName += ".exe"
	}
	dirs, err := windowsTrustedToolDirs()
	if err != nil {
		return "", err
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, fileName)
		resolved, evalErr := filepath.EvalSymlinks(candidate)
		if evalErr != nil || !within(dir, resolved) || !strings.EqualFold(filepath.Ext(resolved), ".exe") {
			continue
		}
		info, statErr := os.Stat(resolved)
		if statErr == nil && info.Mode().IsRegular() {
			return resolved, nil
		}
	}
	return "", errors.New("executable outside configured Windows system tool paths")
}

// buildWindowsIsolatedCommand builds a native Windows command confined to the
// workspace working directory with a minimal sanitized environment and trusted
// system executable resolution. Process-tree containment, handle allowlisting,
// and UI restrictions are enforced by the Windows Job Object in
// command_lifetime_windows.go.
func buildWindowsIsolatedCommand(ctx context.Context, meta jobMeta, root, cwd, scratch string, interactive bool) (*exec.Cmd, error) {
	if !within(root, cwd) {
		return nil, errors.New("working directory escaped Windows isolation root")
	}
	sysRoot, err := windowsSystemRoot()
	if err != nil {
		return nil, err
	}
	executable, err := resolveWindowsIsolatedExecutable(meta.Executable)
	if err != nil {
		return nil, err
	}
	toolDirs, err := windowsTrustedToolDirs()
	if err != nil {
		return nil, err
	}
	env := []string{
		"SYSTEMROOT=" + sysRoot,
		"WINDIR=" + sysRoot,
		"COMSPEC=" + filepath.Join(sysRoot, "System32", "cmd.exe"),
		"TEMP=" + scratch,
		"TMP=" + scratch,
		"USERPROFILE=" + scratch,
		"HOME=" + scratch,
		"PATH=" + strings.Join(toolDirs, ";"),
		"PATHEXT=.EXE",
	}
	if interactive {
		env = append(env, "TERM=xterm-256color")
	}
	cmd := exec.CommandContext(ctx, executable, meta.Args...)
	cmd.Path = executable
	cmd.Env = env
	cmd.Dir = cwd
	return cmd, nil
}

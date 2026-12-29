package desktopbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
)

// MacTCCAppBundleID is the single TCC client identity for AIH on macOS.
// Every launchd job runs through this bundle so Screen Recording, Accessibility,
// Full Disk Access and Automation all attribute to com.meadeo.aihome instead of
// per-path adhoc helpers such as aih-launch or aih-server.
const MacTCCAppBundleID = "com.meadeo.aihome"

var (
	ErrMacTCCAppUnavailable = errors.New("mac_tcc_app_unavailable")
	macTCCAppInstallMutex   sync.Mutex
)

// CanonicalMacTCCAppBundle returns the single canonical AI Home.app path for the
// host user. It intentionally ignores per-test/per-home AIH_HOME_DIR overrides so
// isolated homes never register extra copies of the TCC bundle.
func CanonicalMacTCCAppBundle(hostHome string) string {
	trimmed := strings.TrimSpace(hostHome)
	if trimmed == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(trimmed), ".ai_home", "apps", "AI Home.app")
}

// MacTCCAppExecutable returns Contents/MacOS/ai-home inside bundle.
func MacTCCAppExecutable(bundle string) string {
	return filepath.Join(bundle, "Contents", "MacOS", "ai-home")
}

func verifyMacTCCApp(ctx context.Context, bundle string) error {
	if runtime.GOOS != "darwin" {
		return ErrMacTCCAppUnavailable
	}
	if bundle == "" {
		return fmt.Errorf("%w: empty bundle path", ErrMacTCCAppUnavailable)
	}
	info, err := os.Lstat(bundle)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: bundle directory missing or unsafe: %s", ErrMacTCCAppUnavailable, bundle)
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil || readPlistStringValue(raw, "CFBundleIdentifier") != MacTCCAppBundleID {
		return fmt.Errorf("%w: bundle id mismatch: %s", ErrMacTCCAppUnavailable, bundle)
	}
	exe, err := os.Stat(MacTCCAppExecutable(bundle))
	if err != nil || !exe.Mode().IsRegular() || exe.Mode()&0o111 == 0 {
		return fmt.Errorf("%w: executable missing: %s", ErrMacTCCAppUnavailable, MacTCCAppExecutable(bundle))
	}
	if _, err := runTool(ctx, 15*time.Second, "", nil, "/usr/bin/codesign", "--verify", "--strict", bundle); err != nil {
		return fmt.Errorf("%w: codesign verify: %w", ErrMacTCCAppUnavailable, err)
	}
	req, err := runTool(ctx, 15*time.Second, "", nil, "/usr/bin/codesign", "-d", "-r-", bundle)
	if err != nil {
		return fmt.Errorf("%w: codesign requirement read: %w", ErrMacTCCAppUnavailable, err)
	}
	// Designated requirement must pin only the bundle identifier (never cdhash),
	// so rebuilding or upgrading AI Home.app keeps the user's TCC grants.
	reqText := string(req)
	if !strings.Contains(reqText, "identifier \""+MacTCCAppBundleID+"\"") || strings.Contains(reqText, "cdhash") {
		return fmt.Errorf("%w: designated requirement is not identifier-stable: %s", ErrMacTCCAppUnavailable, strings.TrimSpace(reqText))
	}
	return nil
}

// EnsureMacTCCApp guarantees the canonical AI Home.app exists, is signed with
// the identifier-only designated requirement and is registered in LaunchServices.
// It never removes an existing bundle until a verified replacement is staged on
// the same filesystem, and never substitutes a path-based launcher fallback.
func EnsureMacTCCApp(ctx context.Context, hostHome, serverBinary string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	trimmedHome := strings.TrimSpace(hostHome)
	if trimmedHome == "" {
		return "", fmt.Errorf("%w: host home is empty", ErrMacTCCAppUnavailable)
	}
	absHome, err := filepath.Abs(trimmedHome)
	if err != nil || projectedhome.IsProjected(absHome) {
		return "", fmt.Errorf("%w: unsafe host home %q", ErrMacTCCAppUnavailable, trimmedHome)
	}
	target := CanonicalMacTCCAppBundle(absHome)

	macTCCAppInstallMutex.Lock()
	defer macTCCAppInstallMutex.Unlock()

	const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	if verifyMacTCCApp(ctx, target) == nil {
		_, _ = runTool(ctx, 15*time.Second, "", nil, lsregister, "-f", target)
		return target, nil
	}

	appsDir := filepath.Dir(target)
	if err := os.MkdirAll(appsDir, 0o700); err != nil {
		return "", fmt.Errorf("%w: create apps dir: %w", ErrMacTCCAppUnavailable, err)
	}
	stageRoot, err := os.MkdirTemp(appsDir, ".ai-home-stage-")
	if err != nil {
		return "", fmt.Errorf("%w: create stage dir: %w", ErrMacTCCAppUnavailable, err)
	}
	defer os.RemoveAll(stageRoot)

	serverDir := strings.TrimSpace(serverBinary)
	if serverDir != "" {
		serverDir = filepath.Dir(serverDir)
	}
	repoRoot := findAihRepoRoot(serverDir)
	candidates := []string{}
	if serverDir != "" {
		candidates = append(candidates,
			filepath.Join(serverDir, "AI Home.app"),
			filepath.Join(serverDir, "mac-desktop", "AI Home.app"),
		)
	}
	if repoRoot != "" {
		candidates = append(candidates, filepath.Join(repoRoot, "bin", "native", "darwin-"+macArchKey(), "AI Home.app"))
	}

	for _, candidate := range candidates {
		if filepath.Clean(candidate) == filepath.Clean(target) {
			continue
		}
		if verifyMacTCCApp(ctx, candidate) != nil {
			continue
		}
		stage := filepath.Join(stageRoot, "bundle", "AI Home.app")
		if err := copyMacTCCBundle(candidate, stage); err != nil {
			return "", fmt.Errorf("%w: stage prebuilt bundle: %w", ErrMacTCCAppUnavailable, err)
		}
		if err := verifyMacTCCApp(ctx, stage); err != nil {
			return "", err
		}
		if err := publishDirectory(stage, target); err != nil {
			return "", fmt.Errorf("%w: publish bundle: %w", ErrMacTCCAppUnavailable, err)
		}
		_, _ = runTool(ctx, 15*time.Second, "", nil, lsregister, "-f", target)
		return target, nil
	}

	if repoRoot == "" {
		return "", fmt.Errorf("%w: %s missing and no prebuilt bundle or repo build script found", ErrMacTCCAppUnavailable, target)
	}
	built := filepath.Join(stageRoot, "build", "AI Home.app")
	if _, err := runTool(ctx, 8*time.Minute, repoRoot, nil, "/bin/bash", filepath.Join(repoRoot, "scripts", "build-aihome-app.sh"), built); err != nil {
		return "", fmt.Errorf("%w: build AI Home.app: %w", ErrMacTCCAppUnavailable, err)
	}
	if err := verifyMacTCCApp(ctx, built); err != nil {
		return "", err
	}
	if err := publishDirectory(built, target); err != nil {
		return "", fmt.Errorf("%w: publish built bundle: %w", ErrMacTCCAppUnavailable, err)
	}
	_, _ = runTool(ctx, 15*time.Second, "", nil, lsregister, "-f", target)
	return target, nil
}

func macArchKey() string {
	if runtime.GOARCH == "amd64" {
		return "x64"
	}
	return "arm64"
}

func findAihRepoRoot(starts ...string) string {
	for _, start := range starts {
		if strings.TrimSpace(start) == "" {
			continue
		}
		dir, err := filepath.Abs(start)
		if err != nil {
			continue
		}
		for depth := 0; depth < 7; depth++ {
			script := filepath.Join(dir, "scripts", "build-aihome-app.sh")
			mainSwift := filepath.Join(dir, "native", "aihome-app", "main.swift")
			if isRegularFile(script) && isRegularFile(mainSwift) {
				return dir
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func copyMacTCCBundle(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("mac_tcc_app_symlink_forbidden: %s", path)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("mac_tcc_app_unexpected_entry: %s", path)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			_ = in.Close()
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		inCloseErr := in.Close()
		outCloseErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if inCloseErr != nil {
			return inCloseErr
		}
		if outCloseErr != nil {
			return outCloseErr
		}
		return os.Chmod(target, info.Mode().Perm())
	})
}

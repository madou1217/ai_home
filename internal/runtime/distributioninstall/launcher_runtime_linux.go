//go:build linux

package distributioninstall

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func ensureLauncherRuntime(ctx context.Context, o Options, b Build) error {
	// Headless server installs must not pull a graphical desktop stack.
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	binary := filepath.Join(o.PackageRoot, filepath.FromSlash(b.GoCore.Launcher.Binary))
	check := func() (string, error) {
		out, e := exec.CommandContext(ctx, "ldd", binary).CombinedOutput()
		if e != nil || strings.Contains(string(out), "not found") {
			return string(out), fmt.Errorf("launcher runtime dependency check failed: %v", e)
		}
		return string(out), nil
	}
	if _, e := check(); e == nil {
		fmt.Fprintln(o.Output, "[aih] Launcher runtime dependencies: present")
		return nil
	}
	fmt.Fprintln(o.Output, "[aih] Launcher runtime dependencies missing; resolving via system package manager")
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var args []string
	var tool string
	if p, e := exec.LookPath("apt-get"); e == nil {
		tool = p
		args = []string{"install", "-y", "--no-install-recommends", "libgtk-4-1", "libwebkitgtk-6.0-4", "libjson-glib-1.0-0", "libgdk-pixbuf-2.0-0", "libx11-6"}
	} else if p, e := exec.LookPath("dnf"); e == nil {
		tool = p
		args = []string{"install", "-y", "gtk4", "webkitgtk6.0", "json-glib", "gdk-pixbuf2", "libX11"}
	} else {
		return fmt.Errorf("launcher runtime dependencies cannot be resolved by a supported package manager")
	}
	run := func(a ...string) error {
		bin := tool
		if os.Geteuid() != 0 {
			sudo, e := exec.LookPath("sudo")
			if e != nil {
				return fmt.Errorf("launcher dependency installation requires administrator authorization")
			}
			a = append([]string{bin}, a...)
			bin = sudo
		}
		c := exec.CommandContext(ctx, bin, a...)
		c.Stdin = os.Stdin
		c.Stdout = o.Output
		c.Stderr = o.Output
		return c.Run()
	}
	if strings.HasSuffix(tool, "apt-get") {
		if e := run("update"); e != nil {
			return fmt.Errorf("launcher dependency index update: %w", e)
		}
	}
	if e := run(args...); e != nil {
		return fmt.Errorf("launcher dependency installation failed: %w", e)
	}
	if out, e := check(); e != nil {
		return fmt.Errorf("launcher runtime still unavailable: %s", strings.TrimSpace(out))
	}
	fmt.Fprintln(o.Output, "[aih] Launcher runtime dependencies installed and verified")
	return nil
}

//go:build linux

package distributioninstall

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	ubuntuBwrapProfile = "/usr/share/apparmor/extra-profiles/bwrap-userns-restrict"
	activeBwrapProfile = "/etc/apparmor.d/bwrap-userns-restrict"
)

func ensureLauncherSandbox(ctx context.Context, o Options) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	return EnsureLauncherSandbox(ctx, o.Output)
}

// EnsureLauncherSandbox prepares the distribution's WebKit sandbox prerequisite.
// CI calls this same production entry point, with the kernel restrictions left on.
func EnsureLauncherSandbox(ctx context.Context, output io.Writer) error {
	if output == nil {
		output = io.Discard
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	credential, uid, err := launcherSandboxIdentity()
	if err != nil {
		return err
	}
	bwrap, err := launcherSystemTool("bwrap")
	if err != nil {
		return fmt.Errorf("launcher sandbox requires the distribution bubblewrap package: %w", err)
	}
	probe := func() error {
		probeCtx, done := context.WithTimeout(ctx, 10*time.Second)
		defer done()
		command := exec.CommandContext(probeCtx, bwrap, "--die-with-parent", "--unshare-user", "--unshare-pid", "--unshare-net", "--uid", "0", "--gid", "0", "--ro-bind", "/", "/", "/bin/true")
		if credential != nil {
			command.SysProcAttr = &syscall.SysProcAttr{Credential: credential}
		}
		raw, probeErr := command.CombinedOutput()
		if probeErr != nil {
			return fmt.Errorf("bubblewrap as uid %d: %w: %s", uid, probeErr, strings.TrimSpace(string(raw)))
		}
		return nil
	}
	if err = probe(); err == nil {
		fmt.Fprintf(output, "[aih] Launcher WebKit sandbox verified as uid %d\n", uid)
		return nil
	}
	originalErr := err
	osRelease, releaseErr := os.ReadFile("/etc/os-release")
	restriction, restrictionErr := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	ubuntu := false
	for _, line := range strings.Split(string(osRelease), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok && key == "ID" {
			ubuntu = strings.Trim(value, "\"'") == "ubuntu"
		}
	}
	if releaseErr != nil || restrictionErr != nil || !ubuntu || strings.TrimSpace(string(restriction)) != "1" {
		return fmt.Errorf("launcher sandbox unavailable; ask the system administrator to enable bubblewrap user namespaces before retrying installation: %w", originalErr)
	}
	fmt.Fprintf(output, "[aih] WebKit sandbox is blocked: %v\n[aih] Preparing Ubuntu's restricted bubblewrap AppArmor profile\n", originalErr)

	// Refuse to replace any loaded profile or administrator-authored file. Use
	// parser add mode below, so even a concurrent profile load is not overwritten.
	cat, err := launcherSystemTool("cat")
	if err != nil {
		return err
	}
	var loaded bytes.Buffer
	if err = launcherSandboxPrivileged(ctx, &loaded, cat, "/sys/kernel/security/apparmor/profiles"); err != nil {
		return fmt.Errorf("cannot inspect active AppArmor profiles; administrator authorization is required: %w", err)
	}
	for _, line := range strings.Split(loaded.String(), "\n") {
		name := strings.SplitN(line, " (", 2)[0]
		if name == "bwrap" || name == "unpriv_bwrap" || strings.HasPrefix(name, "bwrap//") || strings.HasPrefix(name, "unpriv_bwrap//") {
			return fmt.Errorf("launcher sandbox is blocked despite existing AppArmor profile %q; profile preserved, ask the administrator to reconcile it: %w", name, originalErr)
		}
	}
	if _, statErr := os.Lstat(ubuntuBwrapProfile); os.IsNotExist(statErr) {
		apt, err := launcherSystemTool("apt-get")
		if err != nil {
			return err
		}
		if err = launcherSandboxPrivileged(ctx, output, apt, "update"); err != nil {
			return fmt.Errorf("Ubuntu sandbox profile package index update failed: %w", err)
		}
		if err = launcherSandboxPrivileged(ctx, output, apt, "install", "-y", "--no-install-recommends", "apparmor-profiles"); err != nil {
			return fmt.Errorf("Ubuntu sandbox profile package installation failed: %w", err)
		}
	} else if statErr != nil {
		return statErr
	}
	if err = launcherRootOwnedFile(ubuntuBwrapProfile); err != nil {
		return err
	}
	query, err := launcherSystemTool("dpkg-query")
	if err != nil {
		return err
	}
	manifest, manifestErr := exec.CommandContext(ctx, query, "-L", "apparmor-profiles").Output()
	owned := false
	for _, path := range strings.Split(string(manifest), "\n") {
		if path == ubuntuBwrapProfile {
			owned = true
			break
		}
	}
	if manifestErr != nil || !owned {
		return fmt.Errorf("%s is not registered to the Ubuntu apparmor-profiles package; local file preserved, ask the administrator to install the distribution profile", ubuntuBwrapProfile)
	}
	dpkg, err := launcherSystemTool("dpkg")
	if err != nil {
		return err
	}
	verified, verifyErr := exec.CommandContext(ctx, dpkg, "--verify", "apparmor-profiles").CombinedOutput()
	if verifyErr != nil {
		return fmt.Errorf("cannot verify the Ubuntu AppArmor package; profile preserved: %w: %s", verifyErr, strings.TrimSpace(string(verified)))
	}
	for _, line := range strings.Split(string(verified), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[len(fields)-1] == ubuntuBwrapProfile {
			return fmt.Errorf("Ubuntu bubblewrap profile has local changes; file preserved, ask the administrator to reconcile %s before retrying", ubuntuBwrapProfile)
		}
	}
	profile, err := os.ReadFile(ubuntuBwrapProfile)
	if err != nil {
		return err
	}
	if !bytes.Contains(profile, []byte("profile bwrap ")) || !bytes.Contains(profile, []byte("profile unpriv_bwrap ")) || !bytes.Contains(profile, []byte("deny capability")) {
		return fmt.Errorf("Ubuntu bubblewrap profile lacks the expected restricted child profile; ask the administrator to update apparmor-profiles")
	}
	if _, statErr := os.Lstat(activeBwrapProfile); statErr == nil {
		if err = launcherRootOwnedFile(activeBwrapProfile); err != nil {
			return err
		}
		existing, readErr := os.ReadFile(activeBwrapProfile)
		if readErr != nil || !bytes.Equal(existing, profile) {
			return fmt.Errorf("existing %s differs from the Ubuntu package; administrator configuration preserved, reconcile it before retrying", activeBwrapProfile)
		}
	} else if os.IsNotExist(statErr) {
		if err = launcherRootOwnedDirectory(filepath.Dir(activeBwrapProfile)); err != nil {
			return err
		}
		shell, err := launcherSystemTool("sh")
		if err != nil {
			return err
		}
		// noclobber creates the root-owned 0644 file atomically and refuses an
		// existing file or symlink. All values are separate argv parameters.
		if err = launcherSandboxPrivileged(ctx, output, shell, "-c", `umask 022; set -C; exec "$3" -- "$1" > "$2"`, "aih-bwrap-profile", ubuntuBwrapProfile, activeBwrapProfile, cat); err != nil {
			return fmt.Errorf("could not create %s without overwriting administrator configuration: %w", activeBwrapProfile, err)
		}
	} else {
		return statErr
	}
	parser, err := launcherSystemTool("apparmor_parser")
	if err != nil {
		return err
	}
	if err = launcherSandboxPrivileged(ctx, output, parser, "--add", activeBwrapProfile); err != nil {
		return fmt.Errorf("Ubuntu restricted bubblewrap profile could not be loaded; no existing profile was replaced, ask the administrator to inspect %s: %w", activeBwrapProfile, err)
	}
	if err = probe(); err != nil {
		return fmt.Errorf("launcher sandbox still unavailable after loading Ubuntu's restricted profile; existing service has not been stopped: %w", err)
	}
	fmt.Fprintf(output, "[aih] Ubuntu restricted bubblewrap profile loaded; WebKit sandbox verified as uid %d\n", uid)
	return nil
}

func launcherSandboxIdentity() (*syscall.Credential, uint32, error) {
	if os.Geteuid() != 0 {
		return nil, uint32(os.Geteuid()), nil
	}
	uid, err := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	if err != nil || uid == 0 {
		return nil, 0, fmt.Errorf("launcher sandbox must be verified as a desktop user; run aih install from that user's graphical session (sudo is requested only for system dependencies)")
	}
	account, err := user.LookupId(strconv.FormatUint(uid, 10))
	if err != nil {
		return nil, 0, fmt.Errorf("cannot resolve the invoking desktop user: %w", err)
	}
	gid, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil {
		return nil, 0, err
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{uint32(gid)}}, uint32(uid), nil
}

func launcherSystemTool(name string) (string, error) {
	for _, dir := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		path, err := filepath.EvalSymlinks(filepath.Join(dir, name))
		if err == nil && launcherRootOwnedFile(path) == nil {
			if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0111 != 0 {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("trusted system tool %s is unavailable; install its distribution package", name)
}

func launcherRootOwnedFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("refusing non-root-owned, writable or non-regular system file %s", path)
	}
	return nil
}

func launcherRootOwnedDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("refusing unsafe AppArmor profile directory %s", path)
	}
	return nil
}

func launcherSandboxPrivileged(ctx context.Context, output io.Writer, tool string, args ...string) error {
	if os.Geteuid() != 0 {
		sudo, err := launcherSystemTool("sudo")
		if err != nil {
			return err
		}
		args = append([]string{"--", tool}, args...)
		tool = sudo
	}
	command := exec.CommandContext(ctx, tool, args...)
	command.Stdin = os.Stdin
	command.Stdout = output
	command.Stderr = output
	return command.Run()
}

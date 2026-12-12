package apps

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// npm moves the previous package aside to a deterministic retirement path
// (.<base>-<sha1 prefix>) and deletes it after a successful reify. An
// interrupted install leaves that directory behind, and every later install of
// the same package then fails with ENOTEMPTY before anything is written. The
// leftover is npm's own trash, never a live installation, so a repair may move
// it away instead of asking the user to clean node_modules by hand.
func clearNPMRetiredPackage(ctx context.Context, target *InstallTarget, plan LifecyclePlan, opts Options) error {
	if target == nil || target.Kind != "cli" || target.Action == "uninstall" || !isNPMPlan(plan) {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	pkg, prefix := npmPlanPackagePrefix(plan.Args)
	if pkg == "" || !filepath.IsAbs(prefix) {
		return nil
	}
	modules := filepath.Join(prefix, "lib", "node_modules")
	if resolvePlatform(opts) == platformWindows {
		modules = filepath.Join(prefix, "node_modules")
	}
	owner := filepath.Join(modules, filepath.FromSlash(pkg))
	retired := npmRetiredPath(owner)
	if _, err := os.Lstat(retired); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	stale := retired + ".aih-stale-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.Rename(retired, stale); err != nil {
		return err
	}
	// Best effort: the rename already unblocked npm.
	_ = os.RemoveAll(stale)
	return nil
}

func isNPMPlan(plan LifecyclePlan) bool {
	switch strings.ToLower(filepath.Base(plan.Command)) {
	case "npm", "npm.cmd":
		return true
	}
	return false
}

// npmPlanPackagePrefix reads the package and global prefix from a plan built by
// jsManagerPlan. Only the package name is needed; tags and versions are dropped.
func npmPlanPackagePrefix(args []string) (pkg, prefix string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--prefix" && i+1 < len(args) {
			prefix = args[i+1]
			i++
			continue
		}
		if value, ok := strings.CutPrefix(arg, "--prefix="); ok {
			prefix = value
			continue
		}
		if pkg != "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch arg {
		case "install", "update", "uninstall", "add", "remove", "global":
			continue
		}
		pkg = sourcePackageName(arg)
	}
	return pkg, prefix
}

// npmRetiredPath mirrors @npmcli/arborist's retirePath: the package directory
// with a leading dot and the first eight alphanumerics of the base64 SHA-1 of
// its absolute path. Both sides must agree or a leftover stays invisible.
func npmRetiredPath(owner string) string {
	sum := sha1.Sum([]byte(owner))
	encoded := base64.StdEncoding.EncodeToString(sum[:])
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		default:
			return -1
		}
	}, encoded)
	if len(cleaned) > 8 {
		cleaned = cleaned[:8]
	}
	return filepath.Join(filepath.Dir(owner), "."+filepath.Base(owner)+"-"+cleaned)
}

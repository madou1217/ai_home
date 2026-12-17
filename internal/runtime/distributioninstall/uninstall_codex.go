package distributioninstall

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
)

func (p *removalPlan) codexHooks() error {
	name := "aih-go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	ownsHelper := func(path string) bool {
		if path == filepath.Join(p.nativeDir, name) {
			return true
		}
		// An update can precede the first self-heal. A package-shaped path
		// alone is not proof that this installation ever owned the hook.
		return p.PackageRoot != "" && p.previousCodexHelper(path, name)
	}
	plan := func() ([]codexhooks.UninstallStep, error) {
		return codexhooks.PlanUninstall(p.HostHome, p.Home, ownsHelper)
	}
	steps, err := plan()
	if err != nil {
		return err
	}
	for _, step := range steps {
		p.add(step.Detail, step.Apply)
	}
	// The server can self-heal a wrapper between preview and shutdown. Check
	// again under the writer lease even if the original plan was empty.
	p.add("核对 Codex 受管包装器已解除", func() error {
		left, err := plan()
		if err != nil {
			return err
		}
		if len(left) != 0 {
			return errors.New("Codex Hook 已变化，请重新预览：" + left[0].Detail)
		}
		return nil
	})
	return nil
}

// The current install transaction already verified by launcher() snapshots
// its immediate predecessor's receipt before publishing the new launcher.
func (p *removalPlan) previousCodexHelper(path, name string) bool {
	current, err := ReadReceipt(p.Home)
	if err != nil || current.PackageRoot != p.PackageRoot || current.Launcher != p.Launcher {
		return false
	}
	dir := filepath.Dir(current.Transaction)
	if filepath.Dir(dir) != transactionRoot(p.Home) {
		return false
	}
	j, ok := readHistoryJournal(p.Home, dir)
	if !ok || j.Phase != "complete" || j.PackageRoot != p.PackageRoot || j.Target != p.Launcher {
		return false
	}
	r := j.PreviousReceipt
	saved := fmt.Sprintf("%x.saved", sha256.Sum256([]byte(receiptPath(p.Home))))
	if !r.Exists || r.Symlink != "" || r.Path != receiptPath(p.Home) || r.Backup != filepath.Join(dir, "host-backup", saved) {
		return false
	}
	if real, err := filepath.EvalSymlinks(r.Backup); err != nil || real != r.Backup {
		return false
	}
	info, err := os.Lstat(r.Backup)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return false
	}
	raw, err := os.ReadFile(r.Backup)
	var old Receipt
	return err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == r.SHA256 && json.Unmarshal(raw, &old) == nil &&
		old.Version == 1 && old.State == "installed" && old.Home == p.Home && old.HostHome == p.HostHome &&
		old.Launcher == p.Launcher && within(filepath.Join(p.Home, "pkg"), old.PackageRoot) &&
		old.Executable == bundleServer(old.PackageRoot) && path == filepath.Join(filepath.Dir(old.Executable), name)
}

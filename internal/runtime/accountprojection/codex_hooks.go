package accountprojection

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// projectCodexHooks makes the host's hook definitions discoverable by a
// specified-account CLI. Hook definitions are executable configuration:
// unlike normal shared files, never migrate or overwrite an existing
// account-local file, and never copy trust state from config.toml.
// Codex owns feature switches and trust decisions.
func (provisioner *Provisioner) projectCodexHooks(sourceRoot, hostRoot string) error {
	source := filepath.Join(sourceRoot, "hooks.json")
	target := filepath.Join(hostRoot, "hooks.json")
	if samePhysicalLocation(source, target) {
		return nil
	}
	info, err := os.Lstat(source)
	if err == nil {
		// Remove only our dangling link, so uninstalling host hooks is reflected.
		if info.Mode()&os.ModeSymlink != 0 && provisioner.linker.IsManaged(source, target) {
			if _, e := os.Lstat(target); errors.Is(e, fs.ErrNotExist) {
				return os.Remove(source)
			}
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	info, err = os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Don't introduce a new executable config link to an unknown target type.
	if !info.Mode().IsRegular() {
		return nil
	}
	return provisioner.linkShared(source, target, false)
}

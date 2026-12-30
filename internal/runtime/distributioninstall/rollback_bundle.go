package distributioninstall

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// verifyRollbackBundle checks the payload that the saved receipt will activate,
// not just the small launcher/binding/receipt backup files. Reuse installation's
// bundle-integrity gate; this does not authenticate a publisher or a signature.
func verifyRollbackBundle(j *journal) error {
	if !j.PreviousReceipt.Exists {
		// A first installation has no previous distribution to reactivate.
		return nil
	}
	record := j.PreviousReceipt
	info, err := os.Lstat(record.Backup)
	if err != nil || record.Symlink != "" || !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return errors.New("rollback_previous_receipt_unavailable")
	}
	// Journal paths retain the installer's private-journal trust boundary.
	// Bound this additional receipt read even if the file grows after Lstat.
	file, err := os.Open(record.Backup)
	if err != nil {
		return fmt.Errorf("rollback_previous_receipt_unavailable: %w", err)
	}
	opened, statErr := file.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = file.Close()
		return errors.New("rollback_previous_receipt_unavailable")
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, 64*1024+1))
	closeErr := file.Close()
	if readErr != nil {
		return fmt.Errorf("rollback_previous_receipt_unavailable: %w", readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("rollback_previous_receipt_unavailable: %w", closeErr)
	}
	var previous Receipt
	if len(raw) > 64*1024 || json.Unmarshal(raw, &previous) != nil || previous.Version != 1 ||
		previous.State != "installed" || !sameInstallPath(previous.Home, j.Home) ||
		!filepath.IsAbs(previous.PackageRoot) || strings.TrimSpace(previous.ReleaseVersion) == "" {
		return errors.New("rollback_previous_receipt_invalid")
	}
	build, err := ReadBuild(previous.PackageRoot)
	if err != nil {
		return fmt.Errorf("rollback_package_unverified: %w", err)
	}
	if build.Version != previous.ReleaseVersion || build.Target != previous.Target ||
		build.GoCore.SHA256 != previous.BinarySHA256 || build.SourceSHA != previous.SourceSHA {
		return errors.New("rollback_package_receipt_mismatch")
	}
	return nil
}

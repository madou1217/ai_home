package networkidentity

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var (
	ErrIdentityRootRecoveryRequired = errors.New("network_identity_root_recovery_required: preserve existing root; no identity creation or legacy fallback")
	ErrIdentityRootUnsupported      = errors.New("network_identity_root_layout_unsupported: no writable new-layout admission")
)

// Only an explicitly fresh, empty, unguarded installation may be initialized.
// This private token cannot be supplied by a profile, JSON root or caller-
// asserted digest. It is NOT a W7Ready token: S1/W1 remain unsupported until
// the complete root verifier and atomic import/recovery protocol are present.
type identityRootAdmission struct {
	rootInfo os.FileInfo
	source   os.FileInfo
	create   bool
}

// Distinguish creation from OPEN_EXISTING BEFORE preparePrivateRoot or the
// Windows lease's owner.lock creation. A retained partial/staged/guarded root
// must not turn into a new identity merely because identity.db is missing.
func prepareIdentityRootIntent(ctx context.Context, root string, allowCreate bool) (intent identityRootAdmission, err error) {
	if e := ctx.Err(); e != nil {
		return intent, e
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || strings.TrimSpace(root) != root || strings.ContainsAny(root, "\x00\r\n") {
		return intent, ErrIdentityRootUnsupported
	}
	_, guardErr := os.Lstat(witnessPolicyDir(root))
	if guardErr != nil && !errors.Is(guardErr, os.ErrNotExist) {
		return intent, guardErr
	}
	info, e := os.Lstat(root)
	if errors.Is(e, os.ErrNotExist) {
		if !allowCreate || guardErr == nil {
			return intent, ErrIdentityRootRecoveryRequired
		}
		if e = preparePrivateRoot(root); e != nil {
			return intent, e
		}
		info, e = os.Lstat(root)
	}
	if e != nil {
		return intent, e
	}
	if e = validatePrivate(root, info, true); e != nil {
		return intent, e
	}
	intent.rootInfo = info
	_, e = os.Lstat(filepath.Join(root, "identity.db"))
	if e == nil {
		return intent, nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return intent, e
	}
	if !allowCreate || guardErr == nil {
		return intent, ErrIdentityRootRecoveryRequired
	}
	if e = emptyIdentityCreationRoot(root, info, false); e != nil {
		return intent, e
	}
	intent.create = true
	return intent, nil
}

// The only post-lease exception is the EXACT Windows lease artifact that
// acquireLease itself creates. A pre-existing owner.lock without a source was
// already refused above. Other files, directories and material are not seeds.
func emptyIdentityCreationRoot(root string, expected os.FileInfo, leased bool) (err error) {
	f, e := os.Open(root)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	actual, e := f.Stat()
	if e != nil || !os.SameFile(actual, expected) {
		return ErrIdentityRootRecoveryRequired
	}
	names, e := f.Readdirnames(2)
	if e != nil && !errors.Is(e, io.EOF) {
		return e
	}
	if len(names) != 0 && !(leased && runtime.GOOS == "windows" && len(names) == 1 && names[0] == "owner.lock") {
		return ErrIdentityRootRecoveryRequired
	}
	current, e := os.Lstat(root)
	if e != nil || !os.SameFile(current, expected) {
		return ErrIdentityRootRecoveryRequired
	}
	return nil
}

// Shared by all four Store.Open wrappers, before witness admission/transition
// and before opening a writable SQLite connection. This is read-only layout
// recognition, not implicit migration, repair, journal replay or key loading.
func inspectIdentityRootAdmission(ctx context.Context, root string, info os.FileInfo, intent identityRootAdmission, required *string) (admission identityRootAdmission, err error) {
	if !os.SameFile(info, intent.rootInfo) {
		return admission, ErrIdentityRootRecoveryRequired
	}
	path, e := readWitnessPolicy(root)
	if e != nil {
		return admission, errors.Join(ErrIdentityRootRecoveryRequired, e)
	}
	if required != nil {
		_, canonical, e := witnessLocations(root, *required)
		if e != nil || path == "" || canonical != path || canonical != *required {
			return admission, wire.ErrBackupWitness
		}
	}
	if intent.create {
		if path != "" || required != nil {
			return admission, ErrIdentityRootRecoveryRequired
		}
		if _, e = os.Lstat(filepath.Join(root, "identity.db")); !errors.Is(e, os.ErrNotExist) {
			return admission, ErrIdentityRootRecoveryRequired
		}
		if e = emptyIdentityCreationRoot(root, info, true); e != nil {
			return admission, e
		}
		return intent, ctx.Err()
	}
	source, fenced, e := inspectIdentityLayoutImage(ctx, root)
	if e != nil {
		return admission, e
	}
	if fenced && path == "" {
		return admission, ErrIdentityRootUnsupported
	}
	if path != "" {
		// Existing reader recognizes exact legacy schema/state only. W1
		// clean/pending/bridge and unfamiliar schemas never reach the ordinary
		// RW witness open. No future-state strings are translated to legacy.
		w, e := openFenceWitness(ctx, root, path)
		if e != nil {
			if errors.Is(e, wire.ErrBackupWitnessRunning) {
				return admission, errors.Join(ErrIdentityRootRecoveryRequired, e)
			}
			return admission, errors.Join(ErrIdentityRootUnsupported, e)
		}
		if e = w.close(); e != nil {
			return admission, e
		}
	}
	admission = identityRootAdmission{rootInfo: info, source: source}
	if e = admission.validateExisting(ctx, root); e != nil {
		return identityRootAdmission{}, e
	}
	return admission, nil
}

func (a identityRootAdmission) validateExisting(ctx context.Context, root string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	current, e := os.Lstat(root)
	if e != nil || !os.SameFile(current, a.rootInfo) {
		return ErrIdentityRootRecoveryRequired
	}
	path := filepath.Join(root, "identity.db")
	current, e = os.Lstat(path)
	if a.create {
		if !errors.Is(e, os.ErrNotExist) {
			return ErrIdentityRootRecoveryRequired
		}
		return nil
	}
	if e != nil || a.source == nil || !sameBackupFile(a.source, current) {
		return ErrIdentityRootRecoveryRequired
	}
	if e = backupNoSidecars(path); e != nil {
		return errors.Join(ErrIdentityRootRecoveryRequired, e)
	}
	return nil
}

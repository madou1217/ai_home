//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

var ErrBindingAdoptionRequired = errors.New("unbound existing authority state requires offline binding inspection and explicit adoption")
var errBindingInspected = errors.New("binding inspection complete")

type BindingReport struct {
	Status            string                   `json:"status"`
	RootIdentity      string                   `json:"rootIdentity"`
	StateIdentity     string                   `json:"stateIdentity"`
	Workspace         string                   `json:"workspace"`
	Marker            string                   `json:"marker,omitempty"`
	ExpectedMarker    string                   `json:"expectedMarker,omitempty"`
	DatabaseIdentity  string                   `json:"databaseIdentity,omitempty"`
	RetainedIdentity  string                   `json:"retainedIdentity,omitempty"`
	Journal           *journal.BindingSnapshot `json:"journal,omitempty"`
	ObservationSHA256 string                   `json:"observationSha256"`
}
type bindingReview struct {
	report       *BindingReport
	digest, note string
}
type bindingIdentity func(string, bool) (string, error)

func InspectAuthorityBinding(ctx context.Context, root, state, workspace string) (BindingReport, error) {
	var report BindingReport
	m, err := newMutator(ctx, root, state, workspace, &bindingReview{report: &report})
	if m != nil {
		_ = m.Close()
		return report, errors.New("unexpected write authority during binding inspection")
	}
	if errors.Is(err, errBindingInspected) {
		return report, nil
	}
	return report, err
}
func AdoptAuthorityBinding(ctx context.Context, root, state, workspace, digest, note string) error {
	note = strings.TrimSpace(note)
	if len(digest) != 64 || len(note) == 0 || len(note) > 1024 || strings.ContainsRune(note, 0) {
		return errors.New("fresh binding observation and bounded operator note required")
	}
	m, err := newMutator(ctx, root, state, workspace, &bindingReview{digest: digest, note: note})
	if err != nil {
		return err
	}
	return m.Close()
}
func reviewAuthorityBinding(ctx context.Context, review *bindingReview, root, state, workspace, marker, dir string, identity bindingIdentity) error {
	db := filepath.Join(dir, "operations.sqlite3")
	retained := filepath.Join(dir, "namespace-retained")
	// New blank state may initialize normally. Existing state without a
	// marker is never silently adopted by a production writer.
	if review == nil {
		if marker != "" {
			if err := preflightRootBinding(marker, root, state, workspace, db); err != nil {
				return err
			}
			// Refuse a substituted DB before the writable open can migrate it.
			database, err := identity(db, false)
			if err != nil {
				return err
			}
			q, err := identity(retained, true)
			if err != nil {
				return err
			}
			snapshot, err := journal.InspectBinding(ctx, dir)
			if err != nil {
				return err
			}
			if snapshot.Workspace != workspace || snapshot.Authority != root || snapshot.Instance == "" || marker != authorityBinding(root, state, workspace, snapshot.Instance, database, q) {
				return ErrAuthorityBinding
			}
			return nil
		}
		// An empty private retained namespace may be created by the read
		// authority before the writer performs its first binding (Windows
		// NewAuthorityWithState pins this directory for NTFS hard-link checks).
		// It contains no prior journal or retained objects and is safe to reuse.
		// Any database sidecar or any entry in that directory is existing state
		// and still requires explicit offline inspection/adoption.
		for _, name := range []string{db, db + "-wal", db + "-shm"} {
			if _, err := os.Lstat(name); err == nil {
				return errors.Join(ErrAuthorityBinding, ErrBindingAdoptionRequired)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if _, err := os.Lstat(retained); err == nil {
			if _, err = identity(retained, true); err != nil {
				return errors.Join(ErrAuthorityBinding, ErrBindingAdoptionRequired, err)
			}
			entries, readErr := os.ReadDir(retained)
			if readErr != nil {
				return readErr
			}
			if len(entries) != 0 {
				return errors.Join(ErrAuthorityBinding, ErrBindingAdoptionRequired)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	r := BindingReport{RootIdentity: root, StateIdentity: state, Workspace: workspace, Marker: marker, Status: "incomplete"}
	var err error
	r.DatabaseIdentity, err = identity(db, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.RetainedIdentity, err = identity(retained, true)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if r.DatabaseIdentity != "" {
		snapshot, e := journal.InspectBinding(ctx, dir)
		if e != nil {
			return e
		}
		r.Journal = &snapshot
		if snapshot.Workspace == workspace && snapshot.Authority == root && r.RetainedIdentity != "" {
			if snapshot.Instance != "" {
				r.ExpectedMarker = authorityBinding(root, state, workspace, snapshot.Instance, r.DatabaseIdentity, r.RetainedIdentity)
			}
			switch {
			case marker == "":
				r.Status = "unbound-legacy"
			case marker == r.ExpectedMarker && r.ExpectedMarker != "":
				r.Status = "bound"
			default:
				r.Status = "mismatch"
			}
		} else if marker == "" && snapshot.Workspace == workspace && snapshot.Authority == root && snapshot.Operations == 0 && r.RetainedIdentity == "" {
			// An interrupted first initialization may have a scoped empty DB
			// but no retained directory yet. Only an explicit adoption can
			// complete it; do not recreate a missing retained history.
			r.Status = "unbound-empty-journal"
		} else {
			r.Status = "mismatch"
		}
	} else if marker == "" && r.RetainedIdentity == "" {
		r.Status = "unbound-empty"
	}
	raw, _ := json.Marshal(r)
	r.ObservationSHA256 = bindingDigest(string(raw))
	if review.report != nil {
		*review.report = r
		return errBindingInspected
	}
	if (r.Status != "unbound-legacy" && r.Status != "unbound-empty-journal") || r.ObservationSHA256 != review.digest {
		return errors.New("binding adoption refused: observation changed, scope differs, or marker already exists")
	}
	return nil
}

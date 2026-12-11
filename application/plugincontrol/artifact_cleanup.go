package plugincontrol

import (
	"context"
	"encoding/json"
	"errors"
)

const artifactCleanupKey = "artifactCleanup"

var errCleanupUnchanged = errors.New("plugin_artifact_cleanup_unchanged")

// ArtifactCleanupResult separates committed installation state from retryable
// filesystem cleanup. Pending records survive restarts in the same control DB.
type ArtifactCleanupResult struct {
	Revision int64
	Pending  int
}

// SetArtifactInUse binds the runtime's active, draining and prepared artifacts.
// A running generation must keep its files until it has released its leases.
func (installer *Installer) SetArtifactInUse(inUse func(string) bool) {
	installer.mu.Lock()
	defer installer.mu.Unlock()
	installer.artifactInUse = inUse
}

func artifactCleanupRecords(state State) ([]installedRecord, error) {
	raw := state.Extra[artifactCleanupKey]
	if len(raw) == 0 {
		return nil, nil
	}
	var records []installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, errors.New("invalid plugin artifact cleanup records")
	}
	return records, nil
}

func queueArtifactCleanup(state *State, records []installedRecord) error {
	pending, err := artifactCleanupRecords(*state)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, old := range pending {
		seen[old.Digest] = true
	}
	for _, old := range records {
		if old.Digest == "" || seen[old.Digest] || digestReferenced(state.Installed, old.Digest) {
			continue
		}
		seen[old.Digest] = true
		pending = append(pending, old)
	}
	return writeArtifactCleanup(state, pending)
}

func writeArtifactCleanup(state *State, records []installedRecord) error {
	if len(records) == 0 {
		delete(state.Extra, artifactCleanupKey)
		return nil
	}
	encoded, err := json.Marshal(records)
	if err != nil {
		return err
	}
	if state.Extra == nil {
		state.Extra = make(map[string]json.RawMessage)
	}
	state.Extra[artifactCleanupKey] = encoded
	return nil
}

// Cleanup retries only previously retired artifacts; it never scans user files.
// Failed or still-running artifacts remain queued instead of failing install.
func (installer *Installer) Cleanup(ctx context.Context) (ArtifactCleanupResult, error) {
	installer.mu.Lock()
	defer installer.mu.Unlock()
	return installer.cleanupLocked(ctx)
}

func (installer *Installer) cleanupLocked(ctx context.Context) (ArtifactCleanupResult, error) {
	var result ArtifactCleanupResult
	updated, err := installer.store.Update(ctx, func(state *State) error {
		result.Revision = state.Revision
		pending, err := artifactCleanupRecords(*state)
		if err != nil {
			return err
		}
		result.Pending = len(pending)
		if len(pending) == 0 {
			return errCleanupUnchanged
		}
		remaining := make([]installedRecord, 0, len(pending))
		for _, old := range pending {
			if digestReferenced(state.Installed, old.Digest) {
				continue
			}
			if (installer.artifactInUse != nil && installer.artifactInUse(old.Digest)) || installer.removeArtifact(old) != nil {
				remaining = append(remaining, old)
			}
		}
		result.Pending = len(remaining)
		if len(remaining) == len(pending) {
			return errCleanupUnchanged
		}
		return writeArtifactCleanup(state, remaining)
	}, nil)
	if errors.Is(err, errCleanupUnchanged) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.Revision = updated.Revision
	return result, nil
}

func (installer *Installer) cleanupCommitted(ctx context.Context, state State) ArtifactCleanupResult {
	records, _ := artifactCleanupRecords(state)
	result := ArtifactCleanupResult{Revision: state.Revision, Pending: len(records)}
	if len(records) == 0 {
		return result
	}
	cleaned, err := installer.cleanupLocked(ctx)
	if err != nil {
		return result
	}
	return cleaned
}

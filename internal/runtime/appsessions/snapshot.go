package appsessions

import (
	"context"
	"errors"
	"os"
	"time"
)

// Snapshot reconciles a complete, atomically published ledger without waiting
// for launch/kill/guard teardown. Never overwrite a writer's newer version.
// List remains the synchronous maintenance path, including orphan cleanup.
func (store *Store) Snapshot(ctx context.Context) ([]Instance, error) {
	before, err := os.Stat(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	document, err := store.loadLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	changed, err := store.refresh(ctx, document, now, false)
	if err != nil {
		return nil, err
	}
	n := len(document.Instances)
	document.Instances = prune(document.Instances, now)
	if changed || n != len(document.Instances) {
		release, lockErr := store.acquireDocument(0)
		if lockErr == nil {
			defer release()
			if current, err := os.Stat(store.path); err == nil && os.SameFile(before, current) {
				if err := store.saveLocked(document); err != nil {
					return nil, err
				}
			}
		} else if !errors.Is(lockErr, os.ErrExist) {
			return nil, lockErr
		}
	}
	return newestFirst(document), nil
}

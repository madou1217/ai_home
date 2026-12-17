package appsessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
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

// HasProxyConsumers is a strict read-only preflight. Unlike Snapshot it
// neither prunes stale rows nor treats a damaged launch ledger as empty.
func (store *Store) HasProxyConsumers(ctx context.Context) (bool, error) {
	s, err := configsnapshot.Read(store.path)
	if err != nil || !s.Exists {
		return false, err
	}
	var d storeDocument
	if s.Path != store.path || json.Unmarshal(s.Content, &d) != nil || d.Version != storeVersion {
		return false, errors.New("invalid launch ledger")
	}
	if _, err = store.refresh(ctx, &d, time.Now(), false); err != nil {
		return false, err
	}
	for _, row := range d.Instances {
		if (row.Proxied || row.ProxyPID > 0 || row.GuardActive) && (row.ActiveNow() || row.pending) {
			return true, nil
		}
	}
	return false, nil
}

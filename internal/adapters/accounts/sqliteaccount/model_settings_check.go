package sqliteaccount

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/madou1217/ai_home/application/modelcatalogsettings"
	"github.com/madou1217/ai_home/application/modelsettingssync"
)

// Every chat timeline append can wake the same WAL watcher. A notification is
// not a policy edit. Never reserve the SQLite writer just to prove a no-op.
// A miss is only a hint: discard the read view before taking the existing
// writer and recompute everything there, including credential guards.
func (store *Store) reconcileWatchedSettings(ctx context.Context) (modelsettingssync.Result, error) {
	if result, hit, err := store.watchedSettingsUnchanged(ctx); hit || err != nil {
		return result, err
	}
	return store.applyModelSettings(ctx, nil, nil)
}

func (store *Store) watchedSettingsUnchanged(ctx context.Context) (modelsettingssync.Result, bool, error) {
	var empty modelsettingssync.Result
	// Keep the observed digest, quarantine and in-memory publication ordered
	// exactly as in applyModelSettings. Wait within the bounded budget instead
	// of immediately escalating to a write transaction on in-process contention.
	admission, cancel := context.WithTimeout(ctx, modelWriteAdmissionBudget)
	defer cancel()
	for !store.routingWrites.TryLock() {
		if err := waitModelWriter(admission, 25*time.Millisecond); err != nil {
			return empty, false, modelAdmissionError(ctx)
		}
	}
	defer store.routingWrites.Unlock()
	if store.modelSettingsDigest == ([32]byte{}) {
		return empty, false, nil
	}
	// Bound pool admission while holding routingWrites, without shortening
	// the lifetime of the read transaction after the connection is acquired.
	conn, err := store.db.Conn(admission)
	if err != nil {
		if admission.Err() != nil {
			return empty, false, modelAdmissionError(ctx)
		}
		return empty, false, err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, false, err
	}
	defer tx.Rollback()
	// A missing table may only be created inside the writer transaction.
	if exists, err := modelSettingsKVExists(ctx, tx); err != nil || !exists {
		return empty, false, err
	}
	check, err := store.checkModelSettings(ctx, tx, nil, nil)
	if err != nil {
		return empty, false, err
	}
	if err = tx.Commit(); err != nil {
		return empty, false, err
	}
	if !store.settingsUnchanged(check) {
		return empty, false, nil
	}
	return modelsettingssync.Result{IgnoredStaleCount: check.plan.IgnoredStaleCount}, true, nil
}

type settingsCheck struct {
	ownership    modelSettingsOwnership
	migrated     bool
	document     *modelsettingssync.Document
	plan         modelsettingssync.Plan
	routes       []indexedRoutingAccount
	digest       [sha256.Size]byte
	relayEfforts *relayEffortSnapshot
}

// Both callers hold routingWrites. A writable mutation is evaluated once,
// under BEGIN IMMEDIATE; the background reader never invokes a mutation.
func (store *Store) settingsUnchanged(check settingsCheck) bool {
	return check.document == nil && check.migrated && len(check.plan.Writes) == 0 && store.modelSettingsDigest == check.digest
}

func (store *Store) checkModelSettings(ctx context.Context, transaction credentialRoutingReader, document *modelsettingssync.Document, mutate modelsettingssync.Mutation) (settingsCheck, error) {
	ownership, migrated, err := readModelSettingsOwnership(ctx, transaction)
	if err != nil {
		return settingsCheck{}, err
	}
	snapshot, err := readModelSettingsSnapshot(ctx, transaction, !migrated)
	if err != nil {
		return settingsCheck{}, err
	}
	if migrated {
		snapshot.Managed = ownership.Keys
	}
	raw, found, err := readModelSettingsKV(ctx, transaction, modelcatalogsettings.DatabaseKey)
	if err != nil {
		return settingsCheck{}, err
	}
	if found {
		var object map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &object); err != nil || object == nil {
			return settingsCheck{}, errors.New("model_settings_document_invalid")
		}
	}
	if mutate != nil {
		next, err := mutate(raw, found)
		if err != nil {
			return settingsCheck{}, err
		}
		if next.Value == "" || next.UpdatedAtMS <= 0 {
			return settingsCheck{}, modelsettingssync.ErrInvalidSettings
		}
		document = &next
	}
	value := raw
	if document != nil {
		value = document.Value
	} else if found {
		encoded, err := json.Marshal(modelcatalogsettings.Normalize(raw))
		if err != nil {
			return settingsCheck{}, err
		}
		value = string(encoded)
	}
	var settings modelsettingssync.Settings
	if found || document != nil {
		settings, err = modelsettingssync.ReadSettings(value)
		if err != nil {
			return settingsCheck{}, err
		}
	}
	plan, err := modelsettingssync.Build(settings, snapshot)
	if err != nil {
		return settingsCheck{}, err
	}
	routes, err := store.readModelSettingsRoutes(ctx, transaction)
	if err != nil {
		// A previous included snapshot is not safe after canonical facts become
		// unreadable. Reset the digest so exact recovery must republish the routes.
		store.routes.quarantineRoutingSnapshot()
		store.modelSettingsDigest = [32]byte{}
		return settingsCheck{}, err
	}
	routeFacts := make([]modelSettingsRouteFact, 0, len(routes))
	for _, entry := range routes {
		routeFacts = append(routeFacts, modelSettingsRouteFact{Ref: entry.account.Ref().String(), Provider: entry.account.ProviderID(), Alias: entry.account.CLIAccountID().Int64(), Enabled: entry.enabled, Excluded: entry.excluded, CredentialExcluded: entry.credentialExcluded, AuthKind: entry.authKind, Models: entry.models})
	}
	input, err := json.Marshal(struct {
		Value     string
		Snapshot  modelsettingssync.Snapshot
		Ownership modelSettingsOwnership
		Routes    []modelSettingsRouteFact
	}{raw, snapshot, ownership, routeFacts})
	if err != nil {
		return settingsCheck{}, err
	}
	digest := sha256.Sum256(input)
	return settingsCheck{ownership: ownership, migrated: migrated, document: document, plan: plan, routes: routes, digest: digest, relayEfforts: buildRelayEffortSnapshot(modelcatalogsettings.Normalize(value))}, nil
}

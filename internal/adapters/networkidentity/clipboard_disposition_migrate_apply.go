package networkidentity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrOutboxMigrationUncertain = errors.New("clipboard_outbox_migration_outcome_uncertain: inspect witness; use outbox-index-recover, never retry blindly")
var ErrExchangeMigrationUncertain = errors.New("clipboard_exchange_migration_outcome_uncertain: inspect witness; use exchange-index-recover, never retry blindly")
var ErrDispositionMigrationUncertain = errors.New("clipboard_disposition_migration_outcome_uncertain: inspect witness; use disposition-index-recover, never retry blindly")

// MigrateDispositionIndex only removes the exact v5 archived disposition
// set. It does not change any active row, cursor, archive, or other class.
func MigrateDispositionIndex(ctx context.Context, root, required, expected, replica string) (result wire.IdentitySchemaFenceStatus, err error) {
	return migrateHistoryAuthority(ctx, root, required, expected, replica, dispositionTransitionTable)
}
func MigrateExchangeIndex(ctx context.Context, root, required, expected, replica string) (wire.IdentitySchemaFenceStatus, error) {
	return migrateHistoryAuthority(ctx, root, required, expected, replica, exchangeTransitionTable)
}
func MigrateOutboxIndex(ctx context.Context, root, required, expected, replica string) (wire.IdentitySchemaFenceStatus, error) {
	return migrateHistoryAuthority(ctx, root, required, expected, replica, outboxTransitionTable)
}
func migrateHistoryAuthority(ctx context.Context, root, required, expected, replica, marker string) (result wire.IdentitySchemaFenceStatus, err error) {
	version := 6
	uncertain := ErrDispositionMigrationUncertain
	if marker == outboxTransitionTable {
		version = 8
		uncertain = ErrOutboxMigrationUncertain
	} else if marker == exchangeTransitionTable {
		version = 7
		uncertain = ErrExchangeMigrationUncertain
	} else if marker != dispositionTransitionTable {
		return result, ErrHistoryIndex
	}
	if !wire.ValidBackupDigest(expected) || !filepath.IsAbs(replica) {
		return result, ErrHistoryIndex
	}
	started := false
	defer func() {
		if err != nil {
			result = wire.IdentitySchemaFenceStatus{}
			if started {
				err = errors.Join(uncertain, err)
			}
		}
	}()
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() {
			if source != nil {
				e = errors.Join(e, source.Close())
			}
		}()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrHistoryIndex
		}
		b, proof, e := verifiedMigratedBinding(ctx, root, w.witnessOwner, source, marker)
		if e != nil {
			return e
		}
		target := *b
		if marker == outboxTransitionTable {
			if !b.MigratedExchanges || b.MigratedOutbox {
				return ErrHistoryIndex
			}
			target.MigratedOutbox = true
		} else if marker == exchangeTransitionTable {
			if !b.MigratedDispositions || b.MigratedExchanges {
				return ErrHistoryIndex
			}
			target.MigratedExchanges = true
		} else {
			if b.MigratedDispositions {
				return ErrHistoryIndex
			}
			target.MigratedDispositions = true
		}
		// The parser's immutable membership is tied to the same catalog
		// digest. Reconcile it under the pinned pair, without reacquiring
		// the primary lease from inside a nested archive read.
		cfg := ReceiptIndexConfig{Directory: b.Directory, Revision: b.Revision}
		idx, e := loadReceiptIndex(ctx, root, w.witnessOwner, cfg)
		if e != nil {
			return e
		}
		if !matchesReceiptBinding(b, &cfg, idx) {
			return ErrHistoryIndex
		}
		pair, e := openMigrationReplicaPair(ctx, root, w.witnessOwner, *b, replica)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, pair.close()) }()
		if e = pair.verify(ctx); e != nil {
			return e
		}
		if e = idx.reconcile(ctx, source); e != nil {
			return e
		}

		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			if e := writeSchemaFence(ctx, dir, f, proof, &target); e != nil {
				return e
			}
			return verifyDispositionTarget(ctx, w.witnessOwner, f, target, proof, idx)
		})
		if e != nil {
			return e
		}
		if after.Digest == before.Digest || after.IdentityBytes > compactionIdentityLimit || after.IdentityBytes+after.MailboxBytes > compactionCombinedLimit || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrHistoryIndex
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryIndex
		}
		pages, e := fencePageBudget(ctx, w.db, schemaFenceWitnessLimit, 512<<10)
		if e != nil {
			return e
		}
		si, e := source.Stat()
		if e != nil {
			return e
		}
		writable, e := openFenceWritable(filepath.Join(root, "identity.db"), si)
		if e != nil {
			return e
		}
		if e = source.Close(); e != nil {
			writable.Close()
			source = nil
			return e
		}
		source = writable
		if e = checkFenceDirectoryWritable(root); e != nil {
			return e
		}
		if e = checkFenceDirectoryWritable(w.path); e != nil {
			return e
		}
		if e = w.promote(ctx, pages); e != nil {
			return e
		}
		if e = pair.verify(ctx); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryIndex
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		started = true
		if e = w.beginExactTransition(ctx, after.Digest, marker); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryIndex
		}
		if e = pair.verify(ctx); e != nil {
			return e
		}
		if e = writeSchemaFence(ctx, root, source, proof, &target); e != nil {
			return e
		}
		finish, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if e = source.Sync(); e != nil {
			return e
		}
		if e = syncWitnessDirectory(root); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, source)
		if e != nil || checked != after {
			return ErrHistoryIndex
		}
		if e = verifyDispositionTarget(finish, w.witnessOwner, source, target, proof, idx); e != nil {
			return e
		}
		if e = pair.verify(finish); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, source)
		if e != nil || checked != after {
			return ErrHistoryIndex
		}
		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrHistoryIndex
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = finish.Err(); e != nil {
			return e
		}
		if e = pair.verify(finish); e != nil {
			return e
		}
		if e = w.finishExactTransition(finish, after.Digest, after.Digest, marker); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		result = wire.IdentitySchemaFenceStatus{Version: version, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, ReceiptIndexBinding: &target}
		return nil
	})
	return result, err
}

func verifyDispositionTarget(ctx context.Context, w *witnessOwner, source *os.File, target wire.ReceiptIndexBinding, proof fenceIdentityProof, idx *receiptIndex) error {
	fenced, actualProof, e := inspectFenceImage(ctx, source)
	if e != nil || !fenced || actualProof != proof {
		return ErrHistoryIndex
	}
	b, e := bindingFromImage(ctx, source)
	if e != nil || b == nil || *b != target {
		return ErrHistoryIndex
	}
	if e = checkReceiptPublicationPolicy(ctx, w, b); e != nil {
		return e
	}
	return idx.reconcile(ctx, source)
}

func RecoverDispositionMigration(ctx context.Context, root, required string, revision int64, replica string) (wire.IdentityCompactionResult, error) {
	return recoverExactMutation(ctx, root, required, revision, replica, dispositionTransitionTable)
}

func RecoverExchangeMigration(ctx context.Context, root, required string, revision int64, replica string) (wire.IdentityCompactionResult, error) {
	return recoverExactMutation(ctx, root, required, revision, replica, exchangeTransitionTable)
}

func RecoverOutboxMigration(ctx context.Context, root, required string, revision int64, replica string) (wire.IdentityCompactionResult, error) {
	return recoverExactMutation(ctx, root, required, revision, replica, outboxTransitionTable)
}

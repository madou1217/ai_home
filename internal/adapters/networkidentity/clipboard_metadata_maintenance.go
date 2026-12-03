package networkidentity

import (
	"context"
	"errors"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Use a freshly opened, offline witnessed Store only. A previously owned
// Manager may have activated a runtime checkpoint or left service work in
// flight even after release. Never publish a new clean proof on an uncertain
// maintenance outcome, including the non-runtime witnessed mode.
func (s *Store) withOfflineMetadataTx(ctx context.Context, knownRejection func(error) bool, work func(identityTx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maintenanceUnsafe {
		return wire.ErrBackupWitnessRunning
	}
	if s.closed || s.managerEverOwned || s.witness == nil {
		return wire.ErrBackupWitness
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		s.maintenanceUnsafe = true
		return errors.Join(err, wire.ErrBackupWitnessRunning)
	}
	if err = verifyDurableSQLite(ctx, tx); err == nil {
		err = work(tx)
	}
	if err != nil {
		rollbackErr := tx.Rollback()
		// Only explicit business rejections plus confirmed rollback are clean.
		// Never classify a wrapped SQL error as a known business rejection.
		if rollbackErr != nil || !knownRejection(err) {
			s.maintenanceUnsafe = true
			return errors.Join(err, rollbackErr, wire.ErrBackupWitnessRunning)
		}
		return err
	}
	if err = tx.Commit(); err != nil {
		s.maintenanceUnsafe = true
		return errors.Join(err, wire.ErrBackupWitnessRunning)
	}
	return nil
}

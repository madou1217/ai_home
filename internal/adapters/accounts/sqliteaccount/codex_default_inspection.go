package sqliteaccount

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// CodexDefaultInspection contains selection metadata only, never credentials.
// Ownership and compatibility state must come from the same read transaction.
type CodexDefaultInspection struct {
	State           HostDefaultState
	HasOwnership    bool
	OwnershipOwner  string
	AccountFound    bool
	AccountProvider string
	CLIAccountID    int64
	Enabled         bool
	HasCredential   bool
}

// InspectCodexHostDefault does not open a mutable Store, migrate, initialize a
// table, recover a journal, or synchronize host files. Missing tables represent
// pre-cutover/unconfigured state; invalid persisted JSON is not swallowed.
func InspectCodexHostDefault(ctx context.Context, root string) (CodexDefaultInspection, error) {
	var out CodexDefaultInspection
	if ctx == nil {
		return out, fmt.Errorf("codex_default_context_invalid")
	}
	path, err := appstate.DatabasePath(root)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if _, err := os.Stat(path); err != nil {
		return out, err
	}
	db, err := appstate.OpenReadOnly(ctx, path)
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	for _, item := range []struct {
		table string
		read  func() error
	}{
		{"account_defaults", func() error {
			return tx.QueryRowContext(ctx, "SELECT account_ref,updated_at_ms FROM account_defaults WHERE provider_id='codex'").Scan(&out.State.Ref, &out.State.Version)
		}},
		{"account_default_ownership", func() error {
			err := tx.QueryRowContext(ctx, "SELECT owner,operation_id,COALESCE(expected_ref,'') FROM account_default_ownership WHERE provider_id='codex'").Scan(&out.OwnershipOwner, &out.State.Operation, &out.State.ExpectedRef)
			out.HasOwnership = err == nil
			return err
		}},
	} {
		var present int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", item.table).Scan(&present); err != nil {
			return out, err
		}
		if present != 0 {
			if err := item.read(); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return out, err
			}
		}
	}
	for _, item := range []struct {
		key   string
		value *string
	}{{appstate.KeyCodexProviderDefault, &out.State.Profile}, {"owner:default:codex", &out.State.Owner}, {appstate.KeyCodexAccountDefault, &out.State.Legacy}} {
		raw, found, err := appstate.ReadRawKV(ctx, tx, item.key)
		if err != nil {
			return out, err
		}
		if found && json.Unmarshal([]byte(raw), item.value) != nil {
			return out, fmt.Errorf("codex_default_state_invalid")
		}
	}
	if out.State.Ref != "" {
		err := tx.QueryRowContext(ctx, `SELECT a.provider_id,a.cli_account_id,a.enabled,
			CASE WHEN c.account_ref IS NULL THEN 0 ELSE 1 END
			FROM accounts a LEFT JOIN account_credentials c ON c.account_ref=a.account_ref
			WHERE a.account_ref=?`, out.State.Ref).Scan(&out.AccountProvider, &out.CLIAccountID, &out.Enabled, &out.HasCredential)
		out.AccountFound = err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
	}
	return out, nil
}

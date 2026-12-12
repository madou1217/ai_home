package sqliteaccount

import (
	"context"
	"fmt"

	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// ListStatusAccounts returns the base rows, including disabled accounts just
// like ListAccountOverviews. A status poll needs neither the per-account quota
// and model subqueries nor the credential, profile and identity joins.
func (store *Store) ListStatusAccounts(ctx context.Context) ([]accountcore.Account, error) {
	const query = `SELECT account_ref, provider_id, cli_account_id, enabled, created_at_ms, updated_at_ms
		FROM accounts ORDER BY account_ref`
	rows, err := store.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("读取状态账号失败: %w", err)
	}
	defer rows.Close()
	var accounts []accountcore.Account
	for rows.Next() {
		account, err := store.scanAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// EffectiveModelSummary counts distinct effective IDs across accounts, not
// routes. The count and both registry timestamps come from one read snapshot.
func (store *Store) EffectiveModelSummary(ctx context.Context) (count int, updatedAtMS int64, err error) {
	const query = `SELECT COUNT(DISTINCT m.model_id) FILTER (WHERE ` + effectiveModelSQL + `),
		MAX(COALESCE(MAX(m.updated_at_ms), 0),
		    COALESCE((SELECT MAX(updated_at_ms) FROM account_model_probes), 0))
		FROM account_models AS m JOIN accounts AS a ON a.account_ref = m.account_ref`
	err = store.db.QueryRowContext(ctx, query).Scan(&count, &updatedAtMS)
	return count, updatedAtMS, err
}

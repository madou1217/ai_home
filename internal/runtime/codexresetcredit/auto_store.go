package codexresetcredit

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// AutoSettings 是账号级「重置卡到期前自动使用」设置与最近一次执行状态。
//
// 它不绑定某一张卡：启用后由调度器按「最早到期的可用卡」判断是否进入保护窗口，
// 并在窗口内自动消费。默认提前 10 分钟。
type AutoSettings struct {
	AccountRef   string `json:"accountRef"`
	Enabled      bool   `json:"enabled"`
	LeadMinutes  int    `json:"leadMinutes"`
	UpdatedAt    int64  `json:"updatedAt"`
	LastRunAt    *int64 `json:"lastRunAt"`
	LastResult   string `json:"lastResult"`
	LastError    string `json:"lastError"`
	LastCreditID string `json:"lastCreditId"`
}

func defaultAutoSettings(accountRef string) AutoSettings {
	return AutoSettings{AccountRef: accountRef, LeadMinutes: DefaultAutoLeadMinutes}
}

func loadAutoSettings(ctx context.Context, aiHomeDir string, accountRef string) (*AutoSettings, error) {
	ref, err := requireAccountRef(accountRef)
	if err != nil {
		return nil, err
	}
	db, err := openResetDatabase(ctx, aiHomeDir, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return readAutoSettings(ctx, db, ref)
}

func readAutoSettings(ctx context.Context, db *sql.DB, ref string) (*AutoSettings, error) {
	var settings AutoSettings
	var enabled int
	var lastRun sql.NullInt64
	err := db.QueryRowContext(ctx,
		`SELECT account_ref, enabled, lead_minutes, updated_at_ms, last_run_at_ms, last_result, last_error, last_credit_id
		   FROM `+resetAutoTable+` WHERE account_ref = ?`, ref,
	).Scan(
		&settings.AccountRef, &enabled, &settings.LeadMinutes, &settings.UpdatedAt,
		&lastRun, &settings.LastResult, &settings.LastError, &settings.LastCreditID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		fallback := defaultAutoSettings(ref)
		return &fallback, nil
	}
	if err != nil {
		return nil, err
	}
	settings.Enabled = enabled != 0
	if lastRun.Valid {
		value := lastRun.Int64
		settings.LastRunAt = &value
	}
	return &settings, nil
}

func saveAutoSettings(
	ctx context.Context,
	aiHomeDir string,
	accountRef string,
	enabled bool,
	leadMinutes int,
	nowMS int64,
) (*AutoSettings, error) {
	ref, err := requireAccountRef(accountRef)
	if err != nil {
		return nil, err
	}
	db, err := openResetDatabase(ctx, aiHomeDir, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO `+resetAutoTable+` (account_ref, enabled, lead_minutes, updated_at_ms)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(account_ref) DO UPDATE SET
		   enabled = excluded.enabled,
		   lead_minutes = excluded.lead_minutes,
		   updated_at_ms = excluded.updated_at_ms`,
		ref, enabledInt, leadMinutes, nowMS,
	); err != nil {
		return nil, err
	}
	return readAutoSettings(ctx, db, ref)
}

func listEnabledAutoSettings(ctx context.Context, aiHomeDir string) ([]AutoSettings, error) {
	db, err := openResetDatabase(ctx, aiHomeDir, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx,
		`SELECT account_ref, enabled, lead_minutes, updated_at_ms, last_run_at_ms, last_result, last_error, last_credit_id
		   FROM `+resetAutoTable+` WHERE enabled = 1 ORDER BY account_ref`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AutoSettings, 0)
	for rows.Next() {
		var settings AutoSettings
		var enabled int
		var lastRun sql.NullInt64
		if err := rows.Scan(
			&settings.AccountRef, &enabled, &settings.LeadMinutes, &settings.UpdatedAt,
			&lastRun, &settings.LastResult, &settings.LastError, &settings.LastCreditID,
		); err != nil {
			return nil, err
		}
		settings.Enabled = enabled != 0
		if lastRun.Valid {
			value := lastRun.Int64
			settings.LastRunAt = &value
		}
		out = append(out, settings)
	}
	return out, rows.Err()
}

func recordAutoRun(
	ctx context.Context,
	aiHomeDir string,
	accountRef string,
	result string,
	errText string,
	creditID string,
	nowMS int64,
) error {
	db, err := openResetDatabase(ctx, aiHomeDir, true)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx,
		`UPDATE `+resetAutoTable+`
		    SET last_run_at_ms = ?, last_result = ?, last_error = ?, last_credit_id = ?
		  WHERE account_ref = ?`,
		nowMS, truncateAutoText(result), truncateAutoText(errText), truncateAutoText(creditID), accountRef,
	)
	return err
}

func truncateAutoText(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 512 {
		return value[:512]
	}
	return value
}

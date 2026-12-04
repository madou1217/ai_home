package managementops

import (
	"context"
	"database/sql"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

const runStorageRowLimit = 100000

// StorageCount is a count of rows in one relation, not a count of unique
// calls, tasks or charges. Truncated means a lower bound.
type StorageCount struct {
	Kind      string `json:"kind"`
	Rows      int64  `json:"rows"`
	Truncated bool   `json:"truncated"`
}
type RunStorage struct {
	ObservedAt int64                          `json:"observed_at_ms"`
	Days       int                            `json:"days"`
	Cutoff     int64                          `json:"cutoff_ms"`
	Database   nativeagentrun.FileStorage     `json:"database"`
	Registry   nativeagentrun.RegistryStorage `json:"registry"`
	Counts     []StorageCount                 `json:"counts"`
	// Deliberately no deletable row counts: all attribution facts are protected.
	Retention string `json:"retention"`
}

func InspectRunStorage(ctx context.Context, home string, days int, now time.Time) (RunStorage, error) {
	out := RunStorage{ObservedAt: now.UnixMilli(), Days: days, Cutoff: now.AddDate(0, 0, -days).UnixMilli(), Retention: "preserve_evidence", Counts: make([]StorageCount, 0, 10)}
	path, err := appstate.DatabasePath(home)
	if err != nil {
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
	// Table names are a fixed internal allowlist. No user SQL.
	for _, kind := range []string{"usage_ledger", "usage_agent_runs", "gateway_agent_tool_events", "gateway_gemini_tool_events", "usage_run_history", "model_usage_records", "native_agent_turn_claims", "model_usage_native_turn_evidence", "native_claude_message_evidence", "native_agent_tool_events"} {
		var row StorageCount
		row.Kind = kind
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM "+kind+" LIMIT ?)", runStorageRowLimit+1).Scan(&row.Rows); err != nil {
			return out, err
		}
		if row.Rows > runStorageRowLimit {
			row.Rows = runStorageRowLimit
			row.Truncated = true
		}
		out.Counts = append(out.Counts, row)
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	out.Database = nativeagentrun.InspectSQLiteFiles(path)
	out.Registry, err = nativeagentrun.InspectStorage(ctx, home, out.Cutoff)
	return out, err
}

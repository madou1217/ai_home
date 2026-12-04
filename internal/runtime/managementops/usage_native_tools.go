package managementops

import (
	"context"
	"database/sql"

	"github.com/madou1217/ai_home/core/usageledger"
)

var nativeToolSchema = []string{
	`CREATE TABLE IF NOT EXISTS native_agent_tool_events(
 provider TEXT NOT NULL,session_id TEXT NOT NULL,call_id TEXT NOT NULL,
 run_id TEXT NOT NULL,task_id TEXT NOT NULL,account_ref TEXT NOT NULL,
 tool_name TEXT NOT NULL,phases INTEGER NOT NULL CHECK(phases BETWEEN 1 AND 7),
 PRIMARY KEY(provider,session_id,call_id,run_id,task_id,account_ref,tool_name)
 ) WITHOUT ROWID`,
	`CREATE INDEX IF NOT EXISTS idx_native_agent_tool_run ON native_agent_tool_events(run_id,provider,account_ref)`,
}

// RecordNativeToolEvent only accepts a previously verified exact task claim.
// Distinct ownership evidence is retained for conflict detection; repeated
// or reordered phases are merged by OR, never counted as additional calls.
func (s *UsageStore) RecordNativeToolEvent(ctx context.Context, e usageledger.NativeToolEvent) (bool, error) {
	phase := e.Phase()
	if s == nil || s.db == nil || phase == 0 || e.AccountRef == "" || !isValidAccountRef(e.AccountRef) {
		return false, usageledger.ErrInvalidQuery
	}
	recorded := false
	err := s.runImmediateTx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO native_agent_tool_events(provider,session_id,call_id,run_id,task_id,account_ref,tool_name,phases)
 SELECT ?,?,?,?,?,?,?,? WHERE EXISTS(
 SELECT 1 FROM native_agent_turn_claims WHERE provider=? AND session_id=? AND turn_id=? AND run_id=? AND account_ref=?
 ) ON CONFLICT(provider,session_id,call_id,run_id,task_id,account_ref,tool_name)
 DO UPDATE SET phases=phases|excluded.phases`, e.Provider, e.SessionID, e.CallID, e.RunID, e.TaskID, e.AccountRef, e.Name, phase, e.Provider, e.SessionID, e.TaskID, e.RunID, e.AccountRef)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		recorded = n > 0
		return err
	})
	return recorded && err == nil, err
}

// queryNativeTools shares the native usage read snapshot. Tool events are
// independent of transcript token evidence, but must not claim a conflicted
// task or a call ID with competing ownership/name or terminal outcomes.
func queryNativeTools(ctx context.Context, tx *sql.Tx, run, provider, account string) (*usageledger.NativeToolUsage, error) {
	out := &usageledger.NativeToolUsage{}
	err := tx.QueryRowContext(ctx, `WITH own AS (
 SELECT e.*,
 EXISTS(SELECT 1 FROM native_agent_tool_events x WHERE x.provider=e.provider AND x.session_id=e.session_id AND x.call_id=e.call_id AND
 (x.run_id<>e.run_id OR x.task_id<>e.task_id OR x.account_ref<>e.account_ref OR x.tool_name<>e.tool_name))
 OR NOT EXISTS(SELECT 1 FROM native_agent_turn_claims c WHERE c.provider=e.provider AND c.session_id=e.session_id AND c.turn_id=e.task_id AND c.run_id=e.run_id AND c.account_ref=e.account_ref)
 OR EXISTS(SELECT 1 FROM native_agent_turn_claims c WHERE c.provider=e.provider AND c.session_id=e.session_id AND c.turn_id=e.task_id AND c.run_id<>e.run_id)
 OR ((e.phases&2)!=0 AND (e.phases&4)!=0) AS conflict
 FROM native_agent_tool_events e WHERE e.run_id=? AND e.provider=? AND e.account_ref=?
 ), calls AS (
 SELECT session_id,call_id,MAX(conflict) conflict,MAX(phases) phases FROM own GROUP BY session_id,call_id
 )
 SELECT COUNT(*),
 COALESCE(SUM(CASE WHEN conflict=0 AND phases=1 THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN conflict=0 AND (phases&2)!=0 THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN conflict=0 AND (phases&4)!=0 THEN 1 ELSE 0 END),0),
 COALESCE(SUM(conflict),0) FROM calls`, run, provider, account).Scan(&out.Observed, &out.PreOnly, &out.Returned, &out.Failed, &out.Conflicted)
	return out, err
}

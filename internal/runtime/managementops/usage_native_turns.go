package managementops

import (
	"context"
	"database/sql"

	"github.com/madou1217/ai_home/core/usageledger"
)

var nativeTurnSchema = []string{
	`CREATE TABLE IF NOT EXISTS model_usage_native_turn_evidence (
          record_id INTEGER PRIMARY KEY,
          event_key TEXT NOT NULL,
          session_id TEXT NOT NULL,
          turn_id TEXT NOT NULL
        )`,
	`CREATE INDEX IF NOT EXISTS idx_model_usage_native_turn ON model_usage_native_turn_evidence(session_id,turn_id)`,
	`CREATE TABLE IF NOT EXISTS native_agent_turn_claims (
          provider TEXT NOT NULL,
          session_id TEXT NOT NULL,
          turn_id TEXT NOT NULL,
          run_id TEXT NOT NULL,
          account_ref TEXT NOT NULL,
          PRIMARY KEY(provider,session_id,turn_id,run_id)
        )`,
	`CREATE INDEX IF NOT EXISTS idx_native_agent_turn_claim_run ON native_agent_turn_claims(run_id,provider,account_ref)`,
	`CREATE TRIGGER IF NOT EXISTS model_usage_native_turn_delete AFTER DELETE ON model_usage_records
          WHEN OLD.provider='codex' AND OLD.source_kind='session_jsonl'
          BEGIN DELETE FROM model_usage_native_turn_evidence WHERE record_id=OLD.id; END`,
	`CREATE TRIGGER IF NOT EXISTS model_usage_native_turn_invalidate
          AFTER UPDATE OF event_key,provider,session_id,source_kind,model,input_tokens,output_tokens,cache_read_input_tokens,cache_creation_input_tokens,reasoning_output_tokens,total_tokens,timestamp_ms ON model_usage_records
          WHEN OLD.provider='codex' AND OLD.source_kind='session_jsonl' AND
          (OLD.event_key IS NOT NEW.event_key OR OLD.provider IS NOT NEW.provider OR OLD.session_id IS NOT NEW.session_id OR OLD.source_kind IS NOT NEW.source_kind OR OLD.model IS NOT NEW.model OR OLD.input_tokens IS NOT NEW.input_tokens OR OLD.output_tokens IS NOT NEW.output_tokens OR OLD.cache_read_input_tokens IS NOT NEW.cache_read_input_tokens OR OLD.cache_creation_input_tokens IS NOT NEW.cache_creation_input_tokens OR OLD.reasoning_output_tokens IS NOT NEW.reasoning_output_tokens OR OLD.total_tokens IS NOT NEW.total_tokens OR OLD.timestamp_ms IS NOT NEW.timestamp_ms)
          BEGIN DELETE FROM model_usage_native_turn_evidence WHERE record_id=OLD.id; END`,
}

// Store the evidence in the same transaction as the newly inserted scanner
// fact. Existing facts do not acquire guessed retroactive turn IDs.
func insertNativeTurnEvidence(ctx context.Context, tx *sql.Tx, result sql.Result, r *normalizedUsageRecord) error {
	if r.Provider != "codex" || r.SourceKind != "session_jsonl" ||
		!usageledger.ValidNativeSession("codex", r.SessionID) || !usageledger.ValidNativeSession("codex", r.nativeTurnID) {
		return nil
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO model_usage_native_turn_evidence(record_id,event_key,session_id,turn_id) VALUES(?,?,?,?)`, id, r.EventKey, r.SessionID, r.nativeTurnID)
	return err
}

// RecordNativeTurnClaim is called only after the hook validates the existing
// launch receipt and session association. Different runs claiming a turn
// are retained as conflicting evidence; neither is allowed to count it.
func (s *UsageStore) RecordNativeTurnClaim(ctx context.Context, run, provider, session, turn, account string) error {
	if s == nil || s.db == nil || (provider != "codex" && provider != "claude") || !usageledger.ValidAgentRunID(run) || !usageledger.ValidNativeSession(provider, session) || !usageledger.ValidNativeSession(provider, turn) || (account == "" || !isValidAccountRef(account)) {
		return usageledger.ErrInvalidQuery
	}
	return s.runImmediateTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO native_agent_turn_claims(provider,session_id,turn_id,run_id,account_ref) VALUES(?,?,?,?,?)`, provider, session, turn, run, account)
		return err
	})
}

const ownNativeTurns = `WITH own AS (
 SELECT c.session_id,c.turn_id,c.account_ref,
 EXISTS(SELECT 1 FROM native_agent_turn_claims other WHERE other.provider=c.provider AND other.session_id=c.session_id AND other.turn_id=c.turn_id AND other.run_id<>c.run_id) AS conflict
 FROM native_agent_turn_claims c WHERE c.run_id=? AND c.provider='codex' AND c.account_ref=?
), candidates AS (
 SELECT r.*,own.turn_id,own.account_ref AS expected_account FROM own
 JOIN model_usage_native_turn_evidence e ON e.session_id=own.session_id AND e.turn_id=own.turn_id
 JOIN model_usage_records r ON r.id=e.record_id AND r.event_key=e.event_key AND r.session_id=e.session_id
 WHERE own.conflict=0 AND r.provider='codex' AND r.source_kind='session_jsonl'
), ambiguous AS (
 SELECT session_id,turn_id FROM candidates GROUP BY session_id,turn_id
 HAVING COUNT(DISTINCT substr(event_key,12,16))>1 OR MAX(CASE WHEN account_ref<>'' AND account_ref<>expected_account THEN 1 ELSE 0 END)=1
), matched AS (
 SELECT c.* FROM candidates c WHERE NOT EXISTS(SELECT 1 FROM ambiguous a WHERE a.session_id=c.session_id AND a.turn_id=c.turn_id)
)`

func (s *UsageStore) QueryNativeRunTurnUsage(ctx context.Context, run, account string) (usageledger.NativeRunTurnUsage, error) {
	return s.queryNativeRunEvidence(ctx, run, account, "codex", ownNativeTurns)
}
func (s *UsageStore) queryNativeRunEvidence(ctx context.Context, run, account, provider, cte string) (usageledger.NativeRunTurnUsage, error) {
	out := usageledger.NativeRunTurnUsage{Models: make([]usageledger.NativeSessionUsage, 0)}
	if s == nil || s.db == nil || !usageledger.ValidAgentRunID(run) || (account == "" || !isValidAccountRef(account)) {
		return out, usageledger.ErrInvalidQuery
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, cte+` SELECT (SELECT COUNT(*) FROM own),(SELECT COUNT(*) FROM own WHERE conflict=1),(SELECT COUNT(*) FROM ambiguous),(SELECT COUNT(*) FROM (SELECT DISTINCT session_id,turn_id FROM matched))`, run, account).Scan(&out.ClaimedTurns, &out.ConflictedTurns, &out.AmbiguousTurns, &out.ObservedTurns)
	if err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, cte+` SELECT model,COUNT(*),SUM(input_tokens)+SUM(cache_read_input_tokens)+SUM(cache_creation_input_tokens),SUM(output_tokens)+SUM(reasoning_output_tokens),SUM(cache_read_input_tokens),SUM(cache_creation_input_tokens),SUM(reasoning_output_tokens),SUM(total_tokens),MIN(timestamp_ms),MAX(timestamp_ms),COUNT(DISTINCT NULLIF(account_ref,'')),SUM(CASE WHEN account_ref='' THEN 1 ELSE 0 END) FROM matched GROUP BY model ORDER BY model LIMIT 101`, run, account)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Models) == 100 {
			return out, usageledger.ErrInvalidQuery
		}
		var r usageledger.NativeSessionUsage
		if err := rows.Scan(&r.Model, &r.Observations, &r.InputTokens, &r.OutputTokens, &r.CacheReadInputTokens, &r.CacheWriteInputTokens, &r.ReasoningOutputTokens, &r.TotalTokens, &r.FirstAtMS, &r.LastAtMS, &r.AccountCount, &r.UnattributedObservations); err != nil {
			return out, err
		}
		out.Models = append(out.Models, r)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	out.Tools, err = queryNativeTools(ctx, tx, run, provider, account)
	if err != nil {
		return out, err
	}
	return out, tx.Commit()
}

package managementops

import (
	"context"
	"database/sql"
	"strings"

	"github.com/madou1217/ai_home/core/usageledger"
)

var nativeClaudeSchema = []string{
	`CREATE TABLE IF NOT EXISTS native_claude_message_evidence (
 event_key TEXT NOT NULL, session_id TEXT NOT NULL, prompt_id TEXT NOT NULL,
 PRIMARY KEY(event_key,session_id,prompt_id)) WITHOUT ROWID`,
	`CREATE INDEX IF NOT EXISTS idx_native_claude_prompt ON native_claude_message_evidence(session_id,prompt_id,event_key)`,
}

// Store identity evidence independently of the winning message frame. The
// existing scanner chooses the most complete settled usage for message.id;
// competing lineage is retained even when the losing frame did not upsert.
func (s *UsageStore) upsertClaudeUsageBatch(ctx context.Context, records []UsageRecordInput, evidence []claudeMessageEvidence) (int, error) {
	items, err := s.normalizeUsageRecordBatch(ctx, records)
	if err != nil {
		return 0, err
	}
	if len(items) == 0 && len(evidence) == 0 {
		return 0, nil
	}
	written := 0
	err = s.runImmediateTx(ctx, func(tx *sql.Tx) error {
		var e error
		written, e = upsertNormalizedUsageTx(ctx, tx, items, s.now().UnixMilli())
		if e != nil {
			return e
		}
		for _, v := range evidence {
			id, ok := strings.CutPrefix(v.eventKey, "claude:message:")
			if !ok || !claudeMessageIDPattern.MatchString(id) || !usageledger.ValidNativeSession("claude", v.session) || !usageledger.ValidNativeSession("claude", v.prompt) {
				continue
			}
			if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO native_claude_message_evidence(event_key,session_id,prompt_id) VALUES(?,?,?)`, v.eventKey, v.session, v.prompt); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if written > 0 {
		s.InvalidateStatsCache()
	}
	return written, nil
}

const ownClaudePrompts = `WITH own AS (
 SELECT c.session_id,c.turn_id,c.account_ref,
 EXISTS(SELECT 1 FROM native_agent_turn_claims other WHERE other.provider='claude' AND other.session_id=c.session_id AND other.turn_id=c.turn_id AND other.run_id<>c.run_id) AS conflict
 FROM native_agent_turn_claims c WHERE c.run_id=? AND c.provider='claude' AND c.account_ref=?
), candidates AS (
 SELECT r.*,own.turn_id,own.account_ref AS expected_account,e.session_id AS evidence_session,
 EXISTS(SELECT 1 FROM native_claude_message_evidence other WHERE other.event_key=e.event_key AND (other.session_id<>e.session_id OR other.prompt_id<>e.prompt_id)) AS lineage_conflict
 FROM own JOIN native_claude_message_evidence e ON e.session_id=own.session_id AND e.prompt_id=own.turn_id
 JOIN model_usage_records r ON r.event_key=e.event_key
 WHERE own.conflict=0 AND r.provider='claude' AND r.source_kind='session_jsonl'
), ambiguous AS (
 SELECT evidence_session,turn_id FROM candidates GROUP BY evidence_session,turn_id
 HAVING MAX(CASE WHEN lineage_conflict=1 OR session_id<>evidence_session OR (account_ref<>'' AND account_ref<>expected_account) THEN 1 ELSE 0 END)=1
), matched AS (
 SELECT c.* FROM candidates c WHERE NOT EXISTS(SELECT 1 FROM ambiguous a WHERE a.evidence_session=c.evidence_session AND a.turn_id=c.turn_id)
)`

// The counters count prompts, not individual assistant messages. A matched
// prompt can contain several settled messages and still have missing evidence.
func (s *UsageStore) QueryNativeRunClaudeUsage(ctx context.Context, run, account string) (usageledger.NativeRunTurnUsage, error) {
	return s.queryNativeRunEvidence(ctx, run, account, "claude", ownClaudePrompts)
}

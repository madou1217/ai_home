package sqliteaccount

import (
	"context"

	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
)

// Result-only references cannot create evidence. Replays are idempotent, and
// differing identities or contradictory client-reported outcomes conflict.
func (s *Store) RecordGatewayToolEvents(ctx context.Context, events []usageledger.GatewayToolEvent) error {
	if s == nil || s.db == nil || ctx == nil || len(events) > 256 {
		return usageledger.ErrInvalidRecord
	}
	if len(events) == 0 {
		return nil
	}
	for _, e := range events {
		if !e.IsValid() {
			return usageledger.ErrInvalidRecord
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range events {
		table := "gateway_agent_tool_events"
		if e.Protocol == inference.ClientProtocolGeminiGenerateContent {
			table = "gateway_gemini_tool_events"
		}
		if e.Phase == usageledger.GatewayToolIssued {
			_, err = tx.ExecContext(ctx, `INSERT INTO `+table+`(run_id,client_scope,protocol,call_digest,identity_digest,phases,identity_conflict)
 VALUES(?,?,?,?,?,1,0) ON CONFLICT(run_id,client_scope,protocol,call_digest) DO UPDATE SET
 identity_conflict=1 WHERE identity_digest<>excluded.identity_digest AND identity_conflict=0`, e.Run.ID, e.Run.Scope, string(e.Protocol), e.CallDigest, e.IdentityDigest)
		} else if e.Protocol == inference.ClientProtocolGeminiGenerateContent {
			// Exact ID plus the name actually rendered to the client; mismatched
			// names are conflicting evidence, never a matched result.
			_, err = tx.ExecContext(ctx, `UPDATE gateway_gemini_tool_events
 SET phases=CASE WHEN identity_digest=? THEN phases|2 ELSE phases END,
 identity_conflict=CASE WHEN identity_digest<>? THEN 1 ELSE identity_conflict END
 WHERE run_id=? AND client_scope=? AND protocol=? AND call_digest=?
 AND ((identity_digest=? AND (phases&2)=0) OR (identity_digest<>? AND identity_conflict=0))`, e.IdentityDigest, e.IdentityDigest, e.Run.ID, e.Run.Scope, string(e.Protocol), e.CallDigest, e.IdentityDigest, e.IdentityDigest)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE gateway_agent_tool_events SET phases=phases|?
 WHERE run_id=? AND client_scope=? AND protocol=? AND call_digest=? AND (phases&?)=0`, e.Phase, e.Run.ID, e.Run.Scope, string(e.Protocol), e.CallDigest, e.Phase)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) QueryGatewayToolUsage(ctx context.Context, id string) ([]usageledger.GatewayToolUsage, error) {
	if s == nil || s.db == nil || ctx == nil || !usageledger.ValidAgentRunID(id) {
		return nil, usageledger.ErrInvalidQuery
	}
	rows, err := s.db.QueryContext(ctx, `SELECT client_scope,count(*),
 sum(CASE WHEN identity_conflict=0 AND phases=1 THEN 1 ELSE 0 END),
 sum(CASE WHEN identity_conflict=0 AND phases=3 THEN 1 ELSE 0 END),
 sum(CASE WHEN identity_conflict=0 AND phases=5 THEN 1 ELSE 0 END),
 sum(CASE WHEN identity_conflict=1 OR phases=7 THEN 1 ELSE 0 END)
 FROM (
 SELECT client_scope,phases,identity_conflict FROM gateway_agent_tool_events WHERE run_id=?
 UNION ALL
 SELECT client_scope,phases,identity_conflict FROM gateway_gemini_tool_events WHERE run_id=?
 ) GROUP BY client_scope ORDER BY client_scope LIMIT 101`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]usageledger.GatewayToolUsage, 0)
	for rows.Next() {
		var r usageledger.GatewayToolUsage
		if err := rows.Scan(&r.ClientScope, &r.Observed, &r.AwaitingResult, &r.Returned, &r.ReportedFailure, &r.Conflicted); err != nil {
			return nil, err
		}
		if len(out) == 100 {
			return nil, usageledger.ErrInvalidQuery
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

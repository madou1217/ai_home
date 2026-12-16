package chatruntime

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
)

// DirectorySession contains only the fields used by the Work sidebar. Exact
// binding lookups and opening a session still use the full session protocol.
type DirectorySession struct {
	SessionID           string `json:"sessionId"`
	Provider            string `json:"provider"`
	ExecutionAccountRef string `json:"executionAccountRef"`
	ProjectPath         string `json:"projectPath"`
	State               string `json:"state"`
	UpdatedAt           int64  `json:"updatedAt"`
	NativeSessionID     string `json:"nativeSessionId,omitempty"`
	Title               string `json:"title"`
	Model               string `json:"model,omitempty"`
	Branch              bool   `json:"branch,omitempty"`
	UnboundFailure      bool   `json:"unboundFailure,omitempty"`
}

// ListSessionDirectory requires explicit project paths. In particular a blank
// path must never turn a directory request into an unfiltered session list.
func (s *Service) ListSessionDirectory(ctx context.Context, paths []string) ([]DirectorySession, error) {
	if len(paths) == 0 || len(paths) > 64 {
		return nil, NewError("chat_directory_project_count_invalid", http.StatusBadRequest, nil)
	}
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path == "" || path != strings.TrimSpace(path) || strings.ContainsRune(path, 0) || seen[path] {
			return nil, NewError("chat_directory_project_invalid", http.StatusBadRequest, nil)
		}
		seen[path] = true
	}
	return s.store.Sessions.listDirectory(ctx, paths)
}

// One prepared, index-ordered LIMIT per project, in one read snapshot. A
// global LIMIT would let one busy project hide every other project's history.
// Filter invisible prewarms *after* LIMIT, just like the single-project list.
const directorySessionsSQL = `SELECT session_id, provider, execution_account_ref, state, updated_at,
	CASE WHEN json_type(runtime_binding_json, '$.nativeSessionId') = 'text'
		THEN json_extract(runtime_binding_json, '$.nativeSessionId') ELSE '' END,
	COALESCE(json_extract(policy_json, '$.title'), ''),
	CASE WHEN json_type(policy_json, '$.model') = 'text' THEN json_extract(policy_json, '$.model') ELSE '' END,
	COALESCE(json_type(policy_json, '$.lineage') = 'object', 0),
	json_type(policy_json, '$.requirementStage') IS NOT NULL OR json_type(runtime_binding_json, '$.requirementStage') IS NOT NULL,
	` + unboundFailureSQL + `
	FROM chat_runtime_sessions WHERE project_path = ? ORDER BY updated_at DESC, session_id LIMIT ?`

func (r *SessionRepository) listDirectory(ctx context.Context, paths []string) ([]DirectorySession, error) {
	out := make([]DirectorySession, 0)
	err := r.db.withReadTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, directorySessionsSQL)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, path := range paths {
			rows, err := stmt.QueryContext(ctx, path, defaultSessionListLimit)
			if err != nil {
				return err
			}
			for rows.Next() {
				var stage bool
				s := DirectorySession{ProjectPath: path}
				if err := rows.Scan(&s.SessionID, &s.Provider, &s.ExecutionAccountRef, &s.State, &s.UpdatedAt,
					&s.NativeSessionID, &s.Title, &s.Model, &s.Branch, &stage, &s.UnboundFailure); err != nil {
					rows.Close()
					return err
				}
				if strings.TrimSpace(s.NativeSessionID) == "" && (stage || s.Branch || !s.UnboundFailure) {
					continue
				}
				out = append(out, s)
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

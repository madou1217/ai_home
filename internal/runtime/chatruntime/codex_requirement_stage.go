package chatruntime

import (
	"context"
	"net/http"
	"strings"
)

// A stage's runtime binding is recorded at session creation. Composer policy edits
// must never widen the permissions of an already claimed planning or review thread.
func requirementStage(session *Session) map[string]any {
	if session == nil {
		return nil
	}
	stage, _ := session.RuntimeBinding["requirementStage"].(map[string]any)
	return stage
}

// Reuse the requirement executor's frozen policy. Older staged sessions without
// this binding retain their original confirm policy instead of being widened.
func requirementStageDoPolicy(stage map[string]any) (CodexApprovalPolicy, error) {
	mode := asString(stage["approvalMode"])
	if mode == "" {
		mode = "confirm"
	}
	return ResolveCodexApprovalModePolicy(mode)
}

func stageThreadParams(params map[string]any, stage map[string]any) map[string]any {
	if stage == nil {
		return params
	}
	p := CloneMap(params)
	config, _ := p["config"].(map[string]any)
	config = CloneMap(config)
	if config == nil {
		config = map[string]any{}
	}
	config["model_reasoning_effort"] = stage["reasoningEffort"]
	p["config"] = config
	p["model"] = stage["model"]
	p["developerInstructions"] = stage["developerInstructions"]
	if stage["stage"] == "do" {
		if policy, err := requirementStageDoPolicy(stage); err == nil {
			p["sandbox"] = policy.ThreadSandbox
			p["approvalPolicy"] = policy.ApprovalPolicy
		}
		// verifyStageThread rejects an invalid frozen policy before any turn.
		return p
	}
	p["sandbox"] = "read-only"
	p["approvalPolicy"] = "never"
	// Retain native filesystem reads under the OS sandbox. Do not expose external writers.
	for _, name := range []string{"hooks", "apply_patch_freeform", "apps", "plugins", "mcp", "collab", "multi_agent", "web_search", "computer_use"} {
		config["features."+name] = false
	}
	config["mcp_servers"] = map[string]any{}
	config["apps._default.enabled"] = false
	p["dynamicTools"] = []any{}
	return p
}
func stageTurnParams(params map[string]any, s *Session) map[string]any {
	stage := requirementStage(s)
	if stage == nil {
		return params
	}
	p := CloneMap(params)
	if stage["stage"] == "do" {
		if policy, err := requirementStageDoPolicy(stage); err == nil {
			p["approvalPolicy"] = policy.ApprovalPolicy
			p["sandboxPolicy"] = CloneMap(policy.TurnSandboxPolicy)
		}
		return p
	}
	if stage["stage"] == "review" {
		// A reviewer must deliver its verdict even when the saved session uses plan approval mode.
		if collaboration, ok := p["collaborationMode"].(map[string]any); ok {
			collaboration["mode"] = "default"
		}
	}
	p["approvalPolicy"] = "never"
	p["sandboxPolicy"] = map[string]any{"type": "readOnly", "networkAccess": false}
	return p
}
func (d *CodexSessionDriver) verifyStageThread(ctx context.Context, active *codexActiveTurn, stage, result map[string]any, mcp CodexHistoryClient) error {
	identity := d.client.GetVerifiedAccountIdentity()
	if identity == nil || !identity.Verified || identity.AccountRef != asString(stage["accountRef"]) {
		return NewError("stage_native_account_mismatch", http.StatusConflict, nil)
	}
	model := asString(result["model"])
	effort := asString(result["reasoningEffort"])
	if model != active.model || effort != "" && effort != active.reasoningEffort {
		return NewError("stage_native_model_settings_mismatch", http.StatusConflict, nil)
	}
	thread, _ := result["thread"].(map[string]any)
	threadID := asString(thread["id"])
	observedTier := asString(result["serviceTier"])
	if observedTier != active.serviceTier && !(active.serviceTier == "fast" && observedTier == "priority") && !(active.serviceTier == "default" && observedTier == "") {
		return NewError("stage_native_service_tier_mismatch", http.StatusConflict, nil)
	}
	if threadID == "" {
		return NewError("stage_native_thread_missing", http.StatusConflict, nil)
	}
	if stage["stage"] == "do" {
		policy, err := requirementStageDoPolicy(stage)
		if err != nil {
			return err
		}
		sandbox, _ := result["sandbox"].(map[string]any)
		if asString(sandbox["type"]) != asString(policy.TurnSandboxPolicy["type"]) || asString(result["approvalPolicy"]) != policy.ApprovalPolicy {
			return NewError("stage_native_execution_policy_mismatch", http.StatusConflict, nil)
		}
	}
	if stage["stage"] != "do" {
		sandbox, _ := result["sandbox"].(map[string]any)
		if sandbox["type"] != "readOnly" || asString(result["approvalPolicy"]) != "never" {
			return NewError("stage_native_readonly_unconfirmed", http.StatusConflict, nil)
		}
		// Recheck the thread-scoped MCP projection before any model turn. A host
		// whose app-server cannot attest to the effective tool set fails closed.
		cursor := ""
		for page := 0; ; page++ {
			if page >= 32 {
				return NewError("stage_native_mcp_inventory_incomplete", http.StatusConflict, nil)
			}
			q := map[string]any{"threadId": threadID, "limit": 100, "detail": "toolsAndAuthOnly"}
			if cursor != "" {
				q["cursor"] = cursor
			}
			response, err := mcp.Request(ctx, "mcpServerStatus/list", q)
			if err != nil {
				return err
			}
			entries, ok := response["data"].([]any)
			if !ok {
				return NewError("stage_native_mcp_inventory_unavailable", http.StatusConflict, nil)
			}
			for _, e := range entries {
				s, valid := e.(map[string]any)
				if !valid {
					return NewError("stage_native_mcp_inventory_unavailable", http.StatusConflict, nil)
				}
				switch tools := s["tools"].(type) {
				case map[string]any:
					if len(tools) > 0 {
						return NewError("stage_external_tools_enabled", http.StatusConflict, nil)
					}
				case []any:
					if len(tools) > 0 {
						return NewError("stage_external_tools_enabled", http.StatusConflict, nil)
					}
				default:
					return NewError("stage_native_mcp_inventory_unavailable", http.StatusConflict, nil)
				}
			}
			next := asString(response["nextCursor"])
			if next == "" {
				break
			}
			if next == cursor {
				return NewError("stage_native_mcp_inventory_incomplete", http.StatusConflict, nil)
			}
			cursor = next
		}
	}
	details := map[string]any{"turnId": active.tc.TurnID, "threadId": threadID, "accountRef": identity.AccountRef, "model": model, "reasoningEffort": effort, "serviceTier": strings.TrimSpace(asString(result["serviceTier"]))}
	if sandbox, ok := result["sandbox"].(map[string]any); ok {
		details["sandbox"] = asString(sandbox["type"])
		if v, ok := sandbox["networkAccess"].(bool); ok {
			details["networkAccess"] = v
		}
	}
	details["approvalPolicy"] = asString(result["approvalPolicy"])
	if home, ok := d.client.GetVerifiedRuntimeHome(); ok {
		details["codexHome"] = home.CodexHome
		details["rolloutPath"] = asString(thread["path"])
	}
	_, err := d.store.UpdateRuntimeBinding(ctx, d.session.SessionID, map[string]any{"requirementStageObserved": details}, nil)
	return err
}

// Prepare an account-scoped driver only long enough to read its native model/list.
// This does not create a canonical session or submit a turn.
func (s *Service) RequirementStageCatalog(ctx context.Context, ref string) (map[string]any, error) {
	if strings.TrimSpace(ref) == "" || ref == GatewayRuntimeScope {
		return nil, NewError("stage_native_account_required", http.StatusUnprocessableEntity, nil)
	}
	draft := &Session{SessionID: BranchSessionID("requirement-catalog:" + ref), Provider: "codex", ExecutionAccountRef: ref, State: "idle", Policy: map[string]any{}}
	p, e := s.actors.Prepare(ctx, draft)
	if e != nil {
		return nil, e
	}
	defer p.Dispose()
	if p.Entry == nil || p.Entry.ComposerCatalog == nil {
		return nil, NewError("stage_native_catalog_unavailable", http.StatusServiceUnavailable, nil)
	}
	return p.Entry.ComposerCatalog(ctx)
}

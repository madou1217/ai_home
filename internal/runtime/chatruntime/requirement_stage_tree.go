package chatruntime

import (
	"context"
	"fmt"
	"sort"
	"time"
)

type stageThread struct {
	id, parent, state string
	turn              string
	terminals         []string
	settingsMismatch  string
	verifiedRoot      bool
	planCwd           string
}

func stageRPCList(ctx context.Context, client CodexRPCClient, method string, params map[string]any) ([]map[string]any, error) {
	result := []map[string]any{}
	seen := map[string]bool{}
	p := CloneMap(params)
	p["limit"] = 100
	for len(result) <= 1000 {
		page, e := client.Request(ctx, method, p)
		if e != nil {
			return nil, e
		}
		rows, ok := page["data"].([]any)
		if !ok {
			return nil, fmt.Errorf("%s 未返回完整列表", method)
		}
		for _, v := range rows {
			row, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s 返回无效记录", method)
			}
			result = append(result, row)
		}
		cursor := asString(page["nextCursor"])
		if cursor == "" {
			return result, nil
		}
		if seen[cursor] {
			return nil, fmt.Errorf("%s 分页游标重复", method)
		}
		seen[cursor] = true
		p["cursor"] = cursor
	}
	return nil, fmt.Errorf("%s 超出本次可验证范围", method)
}
func threadParent(t map[string]any) string {
	if parent := asString(t["parentThreadId"]); parent != "" {
		return parent
	}
	source, _ := t["source"].(map[string]any)
	for _, key := range []string{"subAgent", "subagent"} {
		child, _ := source[key].(map[string]any)
		for _, spawn := range []string{"threadSpawn", "thread_spawn"} {
			details, _ := child[spawn].(map[string]any)
			if p := firstNonEmptyStr(asString(details["parentThreadId"]), asString(details["parent_thread_id"])); p != "" {
				return p
			}
		}
	}
	return ""
}

// Hydration only subscribes to the already-owned thread. Omit model, sandbox,
// approval and tool overrides so the native server restores its saved settings.
// The caller releases this subscription after checking or stopping the whole tree.
func hydrateStageThread(ctx context.Context, client CodexRPCClient, node stageThread, root string, phase, observed map[string]any, subscriptions *[]string) (stageThread, error) {
	result, err := resumeStageThread(ctx, client, phase, map[string]any{"threadId": node.id, "excludeTurns": true})
	if err != nil {
		return node, err
	}
	*subscriptions = append(*subscriptions, node.id)
	t, _ := result["thread"].(map[string]any)
	if asString(t["id"]) != node.id || node.id != root && threadParent(t) != node.parent {
		return node, fmt.Errorf("重新加载的原生线程归属不一致")
	}
	status, _ := t["status"].(map[string]any)
	node.state = asString(status["type"])
	node.verifiedRoot = node.verifiedRoot && projectionRoot(t, root)
	if node.state != "active" && node.state != "idle" {
		return node, fmt.Errorf("原生线程未能按原身份加载")
	}
	sandbox, _ := result["sandbox"].(map[string]any)
	mode, approval := asString(sandbox["type"]), asString(result["approvalPolicy"])
	if node.planCwd != "" && (t["cwd"] != node.planCwd || sandbox["networkAccess"] != false) {
		return node, stageControlMismatch()
	}
	readOnly := mode == "readOnly" && approval == "never" && sandbox["networkAccess"] != true
	if phase["stage"] != "do" && !readOnly {
		return node, fmt.Errorf("重新加载的线程没有保持阶段只读权限")
	}
	if phase["stage"] == "do" {
		policy, policyErr := requirementStageDoPolicy(phase)
		if policyErr != nil {
			return node, policyErr
		}
		if !readOnly && (mode != asString(policy.TurnSandboxPolicy["type"]) || approval != policy.ApprovalPolicy) {
			return node, fmt.Errorf("重新加载的线程与已分配阶段权限不一致")
		}
	}
	if node.id == root {
		if want := asString(observed["approvalPolicy"]); want != "" && approval != want {
			return node, fmt.Errorf("重新加载的原生阶段参数不一致：approvalPolicy")
		}
		for _, field := range []string{"model", "serviceTier", "reasoningEffort"} {
			if want := asString(observed[field]); want != "" && asString(result[field]) != want {
				node.settingsMismatch = field
				break
			}
		}
		if want := asString(observed["sandbox"]); want != "" && mode != want {
			return node, fmt.Errorf("重新加载的原生阶段沙箱与已记录凭证不一致")
		}
	}
	return node, nil
}

// Reuse the exact same filters for the final process ownership check.
func stageDescendantIDs(ctx context.Context, c CodexRPCClient, root string) (map[string]bool, error) {
	ids := make(map[string]bool)
	kinds := []string{"cli", "vscode", "appServer", "exec", "subAgent", "subAgentReview", "subAgentCompact", "subAgentThreadSpawn", "subAgentOther", "unknown"}
	for _, archived := range []bool{false, true} {
		rows, e := stageRPCList(ctx, c, "thread/list", map[string]any{"ancestorThreadId": root, "sourceKinds": kinds, "archived": archived})
		if e != nil {
			return nil, e
		}
		for _, row := range rows {
			id := asString(row["id"])
			if id == "" || id == root {
				return nil, fmt.Errorf("原生后代范围不明确")
			}
			ids[id] = true
		}
	}
	return ids, nil
}

// Every thread affected by stop must have an independently verifiable ancestry
// chain to this stage root. This also protects older servers that ignore a filter.
func stageThreadTree(ctx context.Context, c CodexRPCClient, root string, known []string, phase, observed map[string]any, subscriptions *[]string, evidence *stageShellEvidence) ([]stageThread, error) {
	projectionOnly := evidence != nil && evidence.projection != nil
	ids, err := stageDescendantIDs(ctx, c, root)
	if err != nil {
		return nil, err
	}
	ids[root] = true
	for _, id := range known {
		if id != "" {
			ids[id] = true
		}
	}
	// An ambiguous owner must not even be subscribed for reconciliation.
	if projectionOnly && len(ids) != 1 {
		return nil, stageControlMismatch()
	}
	branches := make(map[string]stageThread, len(ids))
	for id := range ids {
		res, e := c.Request(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false})
		if e != nil {
			return nil, e
		}
		t, _ := res["thread"].(map[string]any)
		if asString(t["id"]) != id {
			return nil, fmt.Errorf("原生线程身份不一致")
		}
		status, _ := t["status"].(map[string]any)
		node := stageThread{id: id, parent: threadParent(t), state: asString(status["type"]), verifiedRoot: projectionRoot(t, root)}
		if node.state != "active" && node.state != "idle" && node.state != "notLoaded" {
			return nil, fmt.Errorf("无法核实原生线程状态")
		}
		if projectionOnly && !node.verifiedRoot {
			return nil, stageControlMismatch()
		}
		if projectionOnly && evidence.projection.Plan != nil {
			node.planCwd = evidence.projection.Cwd
			if node.planCwd == "" || t["cwd"] != node.planCwd {
				return nil, stageControlMismatch()
			}
		}
		branches[id] = node
	}
	for id := range ids {
		cursor := id
		visited := map[string]bool{}
		for cursor != root {
			node, ok := branches[cursor]
			if !ok || node.parent == "" || visited[cursor] {
				return nil, fmt.Errorf("无法确认原生后代归属，未执行停止")
			}
			visited[cursor] = true
			cursor = node.parent
		}
	}
	ordered := []stageThread{}
	for _, node := range branches {
		if node.state == "notLoaded" {
			var err error
			node, err = hydrateStageThread(ctx, c, node, root, phase, observed, subscriptions)
			if err != nil {
				return nil, err
			}
		}
		if node.state == "active" {
			turns, e := stageRPCList(ctx, c, "thread/turns/list", map[string]any{"threadId": node.id, "sortDirection": "desc", "itemsView": "notLoaded"})
			if e != nil {
				return nil, e
			}
			for _, turn := range turns {
				if asString(turn["status"]) == "inProgress" {
					if node.turn != "" {
						return nil, fmt.Errorf("存在多个活动轮次")
					}
					node.turn = asString(turn["id"])
				}
			}
			if node.turn == "" {
				return nil, fmt.Errorf("无法识别活动原生轮次")
			}
		}
		terminals, e := stageRPCList(ctx, c, "thread/backgroundTerminals/list", map[string]any{"threadId": node.id})
		if e != nil {
			return nil, e
		}
		for _, proc := range terminals {
			pid := asString(proc["processId"])
			if pid == "" {
				return nil, fmt.Errorf("后台终端无原生进程标识")
			}
			node.terminals = append(node.terminals, pid)
		}
		ordered = append(ordered, node)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].id < ordered[j].id })
	return ordered, nil
}

// Inspect and drain only between turns, on the same mailbox as turn.submit.
// Never wait inside that mailbox for the active turn's own settlement job.
func (s *Service) RequirementStageQuiescent(ctx context.Context, original *Session, submit *Command, known []string, stop bool) (bool, error) {
	quiet, _, err := s.inspectOwnedStage(ctx, original, submit, known, stop, nil)
	return quiet, err
}

// InspectHeldStage has no interrupt or resume authority. The count is either
// failed commands or missing projections, never an instruction to replay.
func (s *Service) InspectHeldStage(ctx context.Context, original *Session, submit *Command, held StageHold) (int, error) {
	quiet, count, err := s.inspectOwnedStage(ctx, original, submit, nil, false, &held)
	if err != nil {
		return 0, err
	}
	// Zero is meaningful only after checkProjectionPrefix verified a full
	// failed draft and all its commands, and the actor confirmed quiescence.
	structuredPlanComplete := held.Projection != nil && held.Projection.Plan != nil && held.Projection.Plan.Structured
	if !quiet || count < 0 || count == 0 && !held.RuntimeAbort && !held.finishedPlan() && !structuredPlanComplete {
		return 0, stageControlMismatch()
	}
	return count, nil
}

func (s *Service) inspectOwnedStage(ctx context.Context, original *Session, submit *Command, known []string, stop bool, held *StageHold) (bool, int, error) {
	target, e := stageControlFor(original, submit)
	if e != nil || original.ActiveTurn != nil {
		return false, 0, stageControlMismatch()
	}
	bounded, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	actor, e := s.actors.Acquire(bounded, original, nil)
	if e != nil {
		return false, 0, e
	}
	result, e := actor.enqueueSync(bounded, func() (map[string]any, error) {
		if err := bounded.Err(); err != nil {
			return nil, err
		}
		// Pin just this actor across inspection, including hydration cleanup.
		// Registry replacement must not open another mailbox for this session.
		actor.inspectingStage.Store(true)
		defer actor.inspectingStage.Store(false)
		if !s.actors.ownsStageInspection(actor) || actor.turn.IsActive() {
			return nil, stageControlMismatch()
		}
		current, err := s.publisher.RequireSession(bounded, actor.sessionID)
		if err != nil {
			if held != nil {
				return nil, heldStageReadError(err)
			}
			return nil, err
		}
		if current.ActiveTurn != nil || current.State != "idle" && current.State != "closed" || matchStageClaim(current, original) != nil {
			return nil, stageControlMismatch()
		}
		stored, err := s.store.FailedTurns.FindSubmission(bounded, current.SessionID, target.turn)
		if err != nil {
			if held != nil {
				return nil, heldStageReadError(err)
			}
			return nil, err
		}
		if actual, err := stageControlFor(current, stored); err != nil || actual != target {
			return nil, stageControlMismatch()
		}
		var terminal string
		var evidence *stageShellEvidence
		if held == nil {
			terminal, err = s.store.Events.checkStageTerminal(bounded, current, target, stored)
		} else {
			if stop || stored.AcceptedSeq != submit.AcceptedSeq || !CanonicalJSONEquals(current.RuntimeBinding["requirementStageObserved"], original.RuntimeBinding["requirementStageObserved"]) {
				return nil, stageControlMismatch()
			}
			evidence, err = s.store.Events.unresolvedShells(bounded, current, stored, target, *held)
			if err != nil {
				return nil, heldStageReadError(err)
			}
			terminal = "turn.failed"
		}
		if err != nil {
			return nil, err
		}
		quiet, err := s.inspectStageTree(bounded, actor, current, target, known, terminal, stop && target.native != "", evidence)
		count := 0
		if evidence != nil && err == nil && quiet {
			latest, e := s.publisher.RequireSession(bounded, actor.sessionID)
			if e != nil {
				return nil, heldStageReadError(e)
			}
			if latest.State != "idle" || latest.ActiveTurn != nil || latest.LastEventSeq < held.Seq ||
				latest.LastEventSeq > held.Seq && !s.store.Events.trailingHeldRuntime(bounded, original.SessionID, held.Seq, latest.LastEventSeq) ||
				actor.turn.IsActive() || matchStageClaim(latest, original) != nil || !CanonicalJSONEquals(latest.RuntimeBinding["requirementStageObserved"], original.RuntimeBinding["requirementStageObserved"]) {
				return nil, stageControlMismatch()
			}
			if actual, e := stageControlFor(latest, stored); e != nil || actual != target {
				return nil, stageControlMismatch()
			}
			// The native inspection may have taken seconds. Recheck the same
			// hold and its pending work before releasing the actor mailbox.
			if _, err := s.store.ReadHeldStageSnapshot(bounded, original); err != nil {
				return nil, err
			}
			count = evidence.unresolved
			if evidence.projection != nil {
				count = len(evidence.projection.Commands) - len(evidence.commands)
			}
		}
		return map[string]any{"quiet": quiet, "count": count}, err
	})
	count, ok := result["count"].(int)
	return e == nil && ok && result["quiet"] == true, count, e
}

func (r *ActorRegistry) ownsStageInspection(actor *SessionActor) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[actor.sessionID]
	return rec != nil && rec.actor == actor && !actor.disposed.Load()
}

// A first turn interrupted before turn_context can reload with account defaults.
// Confirm only the empty, already idle thread; this is NOT evidence of model use
// and must never authorize interrupting a turn, child or background process.
func emptyInterruptedStage(ctx context.Context, c CodexRPCClient, target stageControlTarget) (bool, error) {
	page, err := c.Request(ctx, "thread/turns/list", map[string]any{
		"threadId": target.thread, "limit": 1, "sortDirection": "desc", "itemsView": "full",
	})
	if err != nil {
		return false, err
	}
	rows, _ := page["data"].([]any)
	if len(rows) != 1 || page["nextCursor"] != nil {
		return false, nil
	}
	turn, _ := rows[0].(map[string]any)
	items, ok := turn["items"].([]any)
	return target.native != "" && turn["id"] == target.native && turn["status"] == "interrupted" &&
		turn["itemsView"] == "full" && ok && len(items) == 0, nil
}

func (s *Service) inspectStageTree(bounded context.Context, actor *SessionActor, session *Session, target stageControlTarget, known []string, terminal string, stop bool, evidence *stageShellEvidence) (quiet bool, err error) {
	stage := requirementStage(session)
	obs, _ := session.RuntimeBinding["requirementStageObserved"].(map[string]any)
	root := target.thread
	driver, ok := actor.driver.(*CodexSessionDriver)
	if !ok || matchStageClaim(session, driver.session) != nil || driver.getNativeThreadID() != root {
		return false, stageControlMismatch()
	}
	if e := driver.client.EnsureConnected(bounded); e != nil {
		return false, e
	}
	client, scoped := driver.client.(*CodexAppServerClient)
	if scoped {
		pinned, e := client.pinPublishedConnection(bounded, nil)
		if e != nil {
			return false, e
		}
		bounded = pinned
	}
	check := func() error {
		if err := bounded.Err(); err != nil {
			return err
		}
		if scoped {
			if _, err := client.pinPublishedConnection(bounded, nil); err != nil {
				return err
			}
		}
		who := driver.client.GetVerifiedAccountIdentity()
		if who == nil || !who.Verified || who.AccountRef != session.ExecutionAccountRef || !s.actors.ownsStageInspection(actor) {
			return stageControlMismatch()
		}
		return nil
	}
	if e := check(); e != nil {
		return false, e
	}
	// Runs after the deferred unsubscribes below, still inside the same
	// mailbox and inspection claim. A terminal root alone is not sufficient.
	var tree []stageThread
	private := scoped && target.native != "" && driver.canParkStage(root)
	if evidence != nil && (!private || stop) {
		return false, stageControlMismatch()
	}
	if private {
		defer func() {
			if !quiet || err != nil {
				return
			}
			// Ordinary parking is optional. For recovery the *proof* after
			// unsubscribe is mandatory, even if parking itself is skipped.
			if check() != nil || !stageScopeStable(bounded, client, root, tree) || check() != nil || !driver.canParkStage(root) {
				if evidence != nil {
					quiet, err = false, stageControlMismatch()
				}
				return
			}
			driver.parkStageProcess(bounded, client, root)
		}()
	}
	var subscriptions []string
	defer func() {
		if len(subscriptions) == 0 {
			return
		}
		release, cancel := context.WithTimeout(context.WithoutCancel(bounded), 3*time.Second)
		defer cancel()
		for _, id := range subscriptions {
			result, releaseErr := driver.client.Request(release, "thread/unsubscribe", map[string]any{"threadId": id})
			status := asString(result["status"])
			if releaseErr == nil && status != "unsubscribed" && status != "notSubscribed" && status != "notLoaded" {
				releaseErr = fmt.Errorf("原生检查订阅未确认释放")
			}
			if releaseErr != nil && err == nil {
				quiet = false
				err = releaseErr
			}
		}
	}()
	tree, e := stageThreadTree(bounded, driver.client, root, known, stage, obs, &subscriptions, evidence)
	if e != nil {
		return false, e
	}
	// A canonical cancellation can reach idle before the native root stops. Only
	// the persisted canonical/native turn pair authorizes interrupting that root.
	for _, n := range tree {
		if n.settingsMismatch != "" {
			if scoped && terminal == "turn.interrupted" && len(tree) == 1 && n.id == root && n.state == "idle" && len(n.terminals) == 0 {
				empty, err := emptyInterruptedStage(bounded, driver.client, target)
				if err != nil {
					return false, err
				}
				if empty {
					return true, check()
				}
			}
			return false, fmt.Errorf("重新加载的原生阶段参数不一致：%s", n.settingsMismatch)
		}
		if n.id == root && n.turn != "" && target.native != n.turn {
			return false, fmt.Errorf("根线程活动轮次不属于本次阶段，未执行停止")
		}
	}
	quiet = true
	for _, node := range tree {
		if node.turn != "" {
			quiet = false
			if stop {
				if e := check(); e != nil {
					return false, e
				}
				if _, e := driver.client.Request(bounded, "turn/interrupt", map[string]any{"threadId": node.id, "turnId": node.turn}); e != nil {
					return false, e
				}
			}
		}
		for _, proc := range node.terminals {
			quiet = false
			if stop {
				if e := check(); e != nil {
					return false, e
				}
				result, e := driver.client.Request(bounded, "thread/backgroundTerminals/terminate", map[string]any{"threadId": node.id, "processId": proc})
				if e != nil {
					return false, e
				}
				if ended, ok := result["terminated"].(bool); !ok || !ended {
					return false, fmt.Errorf("后台终端停止尚未确认")
				}
			}
		}
	}
	if evidence != nil {
		if !quiet || len(tree) != 1 || tree[0].id != root || tree[0].state != "idle" || tree[0].parent != "" || !driver.canParkStage(root) {
			return false, stageControlMismatch()
		}
		if evidence.projection != nil && (!tree[0].verifiedRoot || evidence.projection.Plan != nil && (obs["sandbox"] != "readOnly" || obs["approvalPolicy"] != "never" || obs["networkAccess"] != false)) {
			return false, stageControlMismatch()
		}
		if err := verifyHeldShells(bounded, client, target, evidence); err != nil {
			return false, err
		}
		// A terminal can appear during the full receipt read. Check while
		// subscribed; a not-loaded error is not evidence of an empty list.
		terminals, e := stageRPCList(bounded, client, "thread/backgroundTerminals/list", map[string]any{"threadId": root})
		if e != nil || len(terminals) != 0 {
			return false, stageControlMismatch()
		}
	}
	return quiet, check()
}

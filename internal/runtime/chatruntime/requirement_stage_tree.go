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
	result, err := client.Request(ctx, "thread/resume", map[string]any{"threadId": node.id, "excludeTurns": true})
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
	if node.state != "active" && node.state != "idle" {
		return node, fmt.Errorf("原生线程未能按原身份加载")
	}
	sandbox, _ := result["sandbox"].(map[string]any)
	mode, approval := asString(sandbox["type"]), asString(result["approvalPolicy"])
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
		for _, field := range []string{"model", "serviceTier", "reasoningEffort", "approvalPolicy"} {
			if want := asString(observed[field]); want != "" && asString(result[field]) != want {
				return node, fmt.Errorf("重新加载的原生阶段参数不一致：%s", field)
			}
		}
		if want := asString(observed["sandbox"]); want != "" && mode != want {
			return node, fmt.Errorf("重新加载的原生阶段沙箱与已记录凭证不一致")
		}
	}
	return node, nil
}

// Every thread affected by stop must have an independently verifiable ancestry
// chain to this stage root. This also protects older servers that ignore a filter.
func stageThreadTree(ctx context.Context, c CodexRPCClient, root string, known []string, phase, observed map[string]any, subscriptions *[]string) ([]stageThread, error) {
	ids := map[string]bool{root: true}
	for _, id := range known {
		if id != "" {
			ids[id] = true
		}
	}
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
		node := stageThread{id: id, parent: threadParent(t), state: asString(status["type"])}
		if node.state != "active" && node.state != "idle" && node.state != "notLoaded" {
			return nil, fmt.Errorf("无法核实原生线程状态")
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
func (s *Service) RequirementStageQuiescent(ctx context.Context, sid, turnID string, known []string, stop bool) (quiet bool, err error) {
	bounded, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	session, e := s.publisher.RequireSession(bounded, sid)
	if e != nil {
		return false, e
	}
	stage := requirementStage(session)
	obs, _ := session.RuntimeBinding["requirementStageObserved"].(map[string]any)
	root := asString(obs["threadId"])
	if stage == nil || root == "" || turnID == "" || asString(obs["turnId"]) != turnID || session.ExecutionAccountRef != asString(stage["accountRef"]) {
		return false, fmt.Errorf("缺少本阶段原生线程及账号凭证")
	}
	actor, e := s.actors.Acquire(bounded, session, nil)
	if e != nil {
		return false, e
	}
	driver, ok := actor.driver.(*CodexSessionDriver)
	if !ok {
		return false, fmt.Errorf("本阶段不支持原生子树核验")
	}
	if e = driver.client.EnsureConnected(bounded); e != nil {
		return false, e
	}
	who := driver.client.GetVerifiedAccountIdentity()
	if who == nil || !who.Verified || who.AccountRef != session.ExecutionAccountRef {
		return false, fmt.Errorf("核验子树时执行账号不一致")
	}
	var subscriptions []string
	defer func() {
		if len(subscriptions) == 0 {
			return
		}
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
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
	tree, e := stageThreadTree(bounded, driver.client, root, known, stage, obs, &subscriptions)
	if e != nil {
		return false, e
	}
	// A canonical cancellation can reach idle before the native root stops. Only
	// the persisted canonical/native turn pair authorizes interrupting that root.
	for _, n := range tree {
		if n.id == root && n.turn != "" && (asString(session.RuntimeBinding["stageCanonicalTurnId"]) != turnID || asString(session.RuntimeBinding["stageNativeTurnId"]) != n.turn) {
			return false, fmt.Errorf("根线程活动轮次不属于本次阶段，未执行停止")
		}
	}
	quiet = true
	for _, node := range tree {
		if node.turn != "" {
			quiet = false
			if stop {
				if _, e := driver.client.Request(bounded, "turn/interrupt", map[string]any{"threadId": node.id, "turnId": node.turn}); e != nil {
					return false, e
				}
			}
		}
		for _, proc := range node.terminals {
			quiet = false
			if stop {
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
	return quiet, nil
}

package requirements

import (
	"fmt"
	"reflect"
	"strings"
)

// A transient progress read can omit the model. Only a live progress poll
// can reuse earlier evidence: settlement must stand on its own, including
// interruption, blocked reports and failed turns that contributed steps.
func (r *StageRun) updateObserved(obs StageObservation) {
	if obs.State != "" && obs.State != "running" && obs.State != "draining" {
		r.Observed = obs.Observed
		return
	}
	if obs.Observed == nil {
		if obs.NativeThreadID != "" && obs.NativeThreadID != r.NativeThreadID {
			r.Observed = nil
		}
		return
	}
	if obs.Observed.Model == "" && obs.SessionID == r.SessionID && obs.TurnID == r.TurnID && obs.NativeThreadID == r.NativeThreadID &&
		r.verifyIdentity() == nil && r.Observed.EvidenceSource == obs.Observed.EvidenceSource+" + rollout.turn_context" {
		prior := *r.Observed
		prior.Model, prior.EvidenceSource = "", obs.Observed.EvidenceSource
		if reflect.DeepEqual(&prior, obs.Observed) {
			return
		}
	}
	r.Observed = obs.Observed
}

func (r *StageRun) sharesExecution(other *StageRun) bool {
	return r.SessionID == other.SessionID || r.TurnID == other.TurnID || r.NativeThreadID == other.NativeThreadID
}

func (r *StageRun) verifyDoExit() error {
	if r.BoundaryTurnID != r.TurnID || !publicationSHA.MatchString(r.BoundarySHA) {
		return fmt.Errorf("%w: 缺少本轮 Do 的已确认出口", ErrConflict)
	}
	if r.BoundaryParent != r.InputBoundaryParent {
		return fmt.Errorf("%w: Do 执行期间工作区验收基线已变化，已保留出口，请先核对并重新规划", ErrConflict)
	}
	return nil
}

// Structured only for read-only inspection. The error still participates in
// the same conflict checks and never contains observed identity values.
type stageIdentityGap struct {
	runID, field string
	conflict     error
}

func (g *stageIdentityGap) Error() string { return g.conflict.Error() }
func (g *stageIdentityGap) Unwrap() error { return g.conflict }

// Historical contributors own their frozen dispatch. A later revision may
// legitimately use a different account; it cannot attest to the earlier one.
func (r *StageRun) verifyIdentity() error {
	if r.ID == "" || r.Revision < 1 || strings.TrimSpace(r.SessionID) == "" || strings.TrimSpace(r.TurnID) == "" || strings.TrimSpace(r.NativeThreadID) == "" || r.Unconfirmed != nil {
		return fmt.Errorf("%w: 修订 %d %s 缺少已确认的会话、轮次或原生线程", ErrConflict, r.Revision, r.Stage)
	}
	return r.verifyDispatchIdentity()
}

// Matching the frozen settings alone never establishes a successful turn.
func (r *StageRun) verifyDispatchIdentity() error {
	a, resolved, observed := r.Requested, r.Resolved, r.Observed
	// Report the first field, never the account, provider or model value.
	gap := func(field string) error {
		return &stageIdentityGap{runID: r.ID, field: field,
			conflict: fmt.Errorf("%w: 修订 %d %s 第 %d 次的 %s 证据缺失或与派发不符", ErrConflict, r.Revision, r.Stage, r.Attempt, field)}
	}
	if a.Provider != "codex" || strings.TrimSpace(a.AccountRef) == "" || strings.TrimSpace(a.Model) == "" || strings.TrimSpace(a.ReasoningEffort) == "" {
		return gap("requested")
	}
	for _, source := range []struct {
		name string
		id   *StageIdentity
	}{{"resolved", resolved}, {"observed", observed}} {
		id := source.id
		switch {
		case id == nil || strings.TrimSpace(id.EvidenceSource) == "":
			return gap(source.name + ".evidenceSource")
		case id.Provider != a.Provider:
			return gap(source.name + ".provider")
		case id.AccountRef != a.AccountRef:
			return gap(source.name + ".accountRef")
		case id.Model != a.Model:
			// A server restart can cut the live rollout model read while the
			// rest of the interrupted turn identity is already confirmed. The
			// resumed attempt re-verifies the model from its own terminal context.
			if !(source.name == "observed" && id.Model == "" && resumableBlockedStage(r)) {
				return gap(source.name + ".model")
			}
		case id.ReasoningEffort != a.ReasoningEffort:
			return gap(source.name + ".reasoningEffort")
		}
	}
	// Only an implicit default can be omitted from the native protocol.
	validTier := a.ServiceTier == "fast" && (observed.ServiceTier == "fast" || observed.ServiceTier == "priority") ||
		a.ServiceTier == "default" && (observed.ServiceTier == "default" || observed.ServiceTier == "")
	if resolved.ServiceTier != a.ServiceTier {
		return gap("resolved.serviceTier")
	}
	if !validTier {
		return gap("observed.serviceTier")
	}
	switch r.Stage {
	case "plan", "review":
		if observed.Sandbox == "readOnly" && observed.ApprovalPolicy == "never" && observed.NetworkAccess != nil && !*observed.NetworkAccess {
			return nil
		}
	case "do":
		if observed.Sandbox == "dangerFullAccess" && observed.ApprovalPolicy == "never" || observed.Sandbox == "workspaceWrite" && observed.ApprovalPolicy == "untrusted" {
			return nil
		}
	}
	return fmt.Errorf("%w: 修订 %d %s 原生权限证据缺失或不匹配", ErrConflict, r.Revision, r.Stage)
}

// Check the latest attempt of each phase. Only the active attempt can still
// be settling or paused. A continuation may replace its own native thread.
func (item *Requirement) verifyStageChain(completed bool) error {
	active := item.activeRun()
	if item.Workflow == nil || active == nil || active.ControlIntent != "" || active.Revision != item.ExecutionRevision {
		return fmt.Errorf("%w: 当前阶段或修订不匹配", ErrConflict)
	}
	if _, err := item.StageSessionOrigin(*active); err != nil {
		return err
	}
	var selected []*StageRun
	want := active.Stage
	for i := len(item.StageRuns) - 1; i >= 0; i-- {
		r := &item.StageRuns[i]
		if r.Revision != item.ExecutionRevision || r.Stage != want {
			continue
		}
		if r.Requested != item.Workflow.spec(want) || r.ControlIntent != "" || (r != active || completed) && (r.Status != "completed" || strings.TrimSpace(r.OutputSummary) == "") {
			return fmt.Errorf("%w: %s 阶段配置不一致或缺少完成记录", ErrConflict, want)
		}
		if err := r.verifyIdentity(); err != nil {
			return err
		}
		if r != active {
			if _, err := item.sessionOriginAt(i); err != nil {
				return err
			}
		}
		for _, other := range selected {
			if r.sharesExecution(other) {
				return fmt.Errorf("%w: 阶段间必须使用独立会话、轮次和原生线程", ErrConflict)
			}
		}
		selected = append(selected, r)
		switch want {
		case "review":
			want = "do"
		case "do":
			a := r.Requested
			if item.SessionID != r.SessionID || item.TurnID != r.TurnID || item.AssignedExecution != ExecutionNative ||
				item.AssignedProvider != a.Provider || item.AssignedAccountRef != a.AccountRef || item.AssignedModel != a.Model ||
				item.AssignedEffort != a.ReasoningEffort || item.AssignedServiceTier != a.ServiceTier {
				return fmt.Errorf("%w: Do 轮次与实际派发不一致", ErrConflict)
			}
			want = "plan"
		case "plan":
			return nil
		}
	}
	return fmt.Errorf("%w: 缺少当前修订的 %s 阶段", ErrConflict, want)
}

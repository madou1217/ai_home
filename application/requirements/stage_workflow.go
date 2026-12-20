package requirements

import (
	"context"
	"fmt"
	"strings"
)

type StageAgentSpec struct {
	Name                  string `json:"name"`
	Description           string `json:"description,omitempty"`
	DeveloperInstructions string `json:"developerInstructions,omitempty"`
	Provider              string `json:"provider"`
	AccountRef            string `json:"accountRef"`
	Model                 string `json:"model"`
	ReasoningEffort       string `json:"reasoningEffort"`
	ServiceTier           string `json:"serviceTier"`
}
type WorkflowConfig struct {
	Plan   StageAgentSpec `json:"plan"`
	Do     StageAgentSpec `json:"do"`
	Review StageAgentSpec `json:"review"`
}
type StageIdentity struct {
	Provider        string `json:"provider,omitempty"`
	AccountRef      string `json:"accountRef,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	ServiceTier     string `json:"serviceTier,omitempty"`
	Sandbox         string `json:"sandbox,omitempty"`
	ApprovalPolicy  string `json:"approvalPolicy,omitempty"`
	NetworkAccess   *bool  `json:"networkAccess,omitempty"`
	EvidenceSource  string `json:"evidenceSource,omitempty"`
}
type StageSubagent struct {
	ParentThreadID  string `json:"parentThreadId"`
	ThreadID        string `json:"threadId"`
	Role            string `json:"role,omitempty"`
	Status          string `json:"status,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}
type StageControlReceipt struct {
	// Absent on legacy resumes, which persisted only the trimmed projection.
	InstructionFormat string `json:"instructionFormat,omitempty"`
	RequestID         string `json:"requestId"`
	Action            string `json:"action"`
	Digest            string `json:"digest"`
	ResultRunID       string `json:"resultRunId"`
}
type StageRun struct {
	// Only new review sessions get a history view. Resuming a legacy session
	// must not change its frozen checkout, even across a server upgrade.
	ReviewHistory bool                `json:"reviewHistory,omitempty"`
	Recovery      *StageRecovery      `json:"recovery,omitempty"`
	Unconfirmed   *UnconfirmedOutcome `json:"unconfirmed,omitempty"`
	// A verified, live loop.continue decision persisted before any new claim.
	DeferredLoopID      string                `json:"deferredLoopId,omitempty"`
	ControlReceipts     []StageControlReceipt `json:"controlReceipts,omitempty"`
	ID                  string                `json:"id"`
	Revision            int                   `json:"revision"`
	Attempt             int                   `json:"attempt"`
	Stage               string                `json:"stage"`
	Status              string                `json:"status"`
	ParentRunID         string                `json:"parentRunId,omitempty"`
	InputBoundarySHA    string                `json:"inputBoundarySha,omitempty"`
	InputBoundaryParent string                `json:"inputBoundaryParent,omitempty"`
	BoundaryTurnID      string                `json:"boundaryTurnId,omitempty"`
	BoundarySHA         string                `json:"boundarySha,omitempty"`
	BoundaryParent      string                `json:"boundaryParent,omitempty"`
	CandidateSHA        string                `json:"candidateSha,omitempty"`
	Requested           StageAgentSpec        `json:"requested"`
	Resolved            *StageIdentity        `json:"resolved,omitempty"`
	Observed            *StageIdentity        `json:"observed,omitempty"`
	SessionID           string                `json:"sessionId,omitempty"`
	TurnID              string                `json:"turnId,omitempty"`
	NativeThreadID      string                `json:"nativeThreadId,omitempty"`
	Subagents           []StageSubagent       `json:"subagents,omitempty"`
	CurrentAction       string                `json:"currentAction,omitempty"`
	NextAction          string                `json:"nextAction,omitempty"`
	LastActivityAt      int64                 `json:"lastActivityAt,omitempty"`
	OutputSummary       string                `json:"outputSummary,omitempty"`
	Verdict             string                `json:"verdict,omitempty"`
	BlockedReason       string                `json:"blockedReason,omitempty"`
	CreatedAt           int64                 `json:"createdAt"`
	UpdatedAt           int64                 `json:"updatedAt"`
	// Every submitted turn has a unique durable command ID, including after an interruption.
	Generation    int    `json:"generation,omitempty"`
	Cursor        int64  `json:"cursor,omitempty"`
	ControlIntent string `json:"controlIntent,omitempty"`
	Instruction   string `json:"instruction,omitempty"`
}
type StageCatalogModel struct {
	ID               string   `json:"id"`
	Label            string   `json:"label"`
	SupportedEfforts []string `json:"supportedEfforts"`
	DefaultEffort    string   `json:"defaultEffort,omitempty"`
}
type StageCatalog struct {
	Provider     string              `json:"provider"`
	AccountRef   string              `json:"accountRef"`
	Models       []StageCatalogModel `json:"models"`
	ServiceTiers []string            `json:"serviceTiers"`
	Source       string              `json:"source"`
}
type StageObservation struct {
	Unconfirmed *UnconfirmedOutcome
	// True only for a new turn acknowledged by this live dispatch, never recovery.
	Submitted                              bool
	SessionID, TurnID, NativeThreadID      string
	State, Final, Summary, Verdict, Reason string
	CurrentAction, NextAction              string
	LastActivityAt                         int64
	Observed                               *StageIdentity
	Resolved                               *StageIdentity
	Subagents                              []StageSubagent
	BoundarySHA, BoundaryParent            string
	Cursor                                 int64
	HadWork                                bool
	Updates                                []ProgressUpdate
}
type StageRuntime interface {
	// Local point lookup and a non-blocking request for normal renewal.
	// Neither operation waits for provider I/O or creates a session.
	CheckStageAccount(context.Context, string, string) (needsRefresh bool, err error)
	RequestStageRenewal(provider, ref string)
	StageCatalog(context.Context, string, string) (StageCatalog, error)
	StartStage(context.Context, Requirement, StageRun, string) (StageObservation, error)
	ObserveStage(context.Context, Requirement, StageRun) (StageObservation, error)
	StopStage(context.Context, Requirement, StageRun) (StageObservation, error)
	VerifyStageStopped(context.Context, Requirement, StageRun) error
}

func (s *Service) SetStageRuntime(rt StageRuntime) { s.stageRuntime = rt }
func (s *Service) StageCatalog(ctx context.Context, provider, ref string) (StageCatalog, error) {
	if s.stageRuntime == nil {
		return StageCatalog{}, ErrUnavailable
	}
	return s.stageRuntime.StageCatalog(ctx, provider, ref)
}
func (s *Service) StageRuns(ctx context.Context, id string) ([]StageRunView, error) {
	item, e := s.store.GetRequirement(ctx, id)
	if e != nil {
		return nil, e
	}
	views := make([]StageRunView, len(item.StageRuns))
	for i := range item.StageRuns {
		r := &item.StageRuns[i]
		views[i] = StageRunView{StageRun: r.displayFailure(), StepBlockage: stepBlockage(item.pausedSteps(r))}
	}
	return views, nil
}
func (w *WorkflowConfig) spec(stage string) StageAgentSpec {
	switch stage {
	case "plan":
		return w.Plan
	case "do":
		return w.Do
	case "review":
		return w.Review
	}
	return StageAgentSpec{}
}
func validateWorkflow(w *WorkflowConfig, kind string) error {
	if w == nil {
		return nil
	}
	if kind != "" && kind != WorkspaceKindLocal {
		return fmt.Errorf("%w: 阶段工作流仅支持本机工作区", ErrInvalid)
	}
	for _, n := range []string{"plan", "do", "review"} {
		a := w.spec(n)
		if a.Provider != "codex" || !strings.HasPrefix(a.AccountRef, "acct_") || strings.TrimSpace(a.Name) == "" || len([]rune(a.Name)) > 100 || strings.TrimSpace(a.Model) == "" || strings.TrimSpace(a.ReasoningEffort) == "" || (a.ServiceTier != "fast" && a.ServiceTier != "default") || len([]rune(a.DeveloperInstructions)) > 12000 || len([]rune(a.Description)) > 1000 {
			return fmt.Errorf("%w: %s 需填写本机 Codex 原生账号、名称、模型、推理强度及 fast/default 服务档位", ErrInvalid, n)
		}
	}
	return nil
}
func (item *Requirement) activeRun() *StageRun {
	for i := len(item.StageRuns) - 1; i >= 0; i-- {
		if item.StageRuns[i].ID == item.ActiveStageRunID {
			return &item.StageRuns[i]
		}
	}
	return nil
}
func (s *Service) saveStage(ctx context.Context, item *Requirement, run *StageRun, kind, note string) error {
	event := s.stageEvent(item, run, kind, note)
	e := s.store.SaveRequirementWithEvent(ctx, *item, event)
	if e == nil {
		s.Notify()
	}
	return e
}

// Only stage-aware stores need batch writes. Legacy stores keep their existing contract.
type stageEventStore interface {
	SaveRequirementWithEvents(context.Context, Requirement, []Event) error
}

func (s *Service) stageEvent(item *Requirement, run *StageRun, kind, note string) Event {
	now := s.Now()
	if now <= item.UpdatedAt {
		now = item.UpdatedAt + 1
	}
	run.UpdatedAt = now
	syncStageProjection(item, run)
	item.UpdatedAt, item.ProgressNote = now, note
	return Event{ID: s.newID("evt"), RequirementID: item.ID, Kind: "stage." + kind, Message: run.Stage + " · " + note, At: now, Actor: "runtime", StepIndex: -1, StageRunID: run.ID, TurnID: run.TurnID, Revision: run.Revision, Progress: item.Progress}
}
func stageApproval(item *Requirement, sha string) error {
	if item.Workflow == nil {
		return nil
	}
	r := item.activeRun()
	if r == nil || r.Stage != "review" || r.Status != "completed" || r.Verdict != "approve" || r.Revision != item.ExecutionRevision || r.CandidateSHA != sha || sha == "" {
		return fmt.Errorf("%w: 当前候选尚无独立审核阶段的通过结论", ErrConflict)
	}
	// Older versions could freeze a different candidate and review it again.
	// Only re-inspect an already published, immutable receipt. New approvals,
	// submissions and first publications always need the complete Do chain.
	if (item.Status == StatusDone || item.Status == StatusArchived) && hasSourceReceipt(*item) &&
		item.CommitSHA == sha && (r.BoundarySHA == "" || r.BoundarySHA == sha) {
		return nil
	}
	if err := item.verifyStageChain(true); err != nil {
		return err
	}
	return item.checkReviewSource()
}

// A Do launch can be blocked before the provider creates any native turn
// (for example, its resume frame exceeded the runtime bound). That attempt
// had no workspace exit snapshot; its input boundary is still the exact
// tree, so replanning may verify and reuse it without inventing a turn.
func (r StageRun) preNativeNotStarted() bool {
	if r.Status != "blocked" || r.Stage != "do" || r.InputBoundarySHA == "" || r.BoundarySHA != "" {
		return false
	}
	return r.BlockedReason == "阶段在建立原生线程之前失败" || r.BlockedReason == "原生历史帧超过上限，尚未建立本轮原生轮次"
}

func (r StageRun) continuationBoundary() (string, string, error) {
	if r.preNativeNotStarted() {
		return r.InputBoundarySHA, r.InputBoundaryParent, nil
	}
	if r.BoundarySHA != "" && (r.Stage != "do" || r.TurnID != "" && r.BoundaryTurnID == r.TurnID) {
		return r.BoundarySHA, r.BoundaryParent, nil
	}
	if r.Stage == "do" && r.TurnID != "" {
		return "", "", fmt.Errorf("%w: 本次执行无已确认的工作区出口快照", ErrConflict)
	}
	return r.InputBoundarySHA, r.InputBoundaryParent, nil
}

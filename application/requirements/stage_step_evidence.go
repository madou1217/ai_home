package requirements

import (
	"context"
	"fmt"
	"strings"
)

type stageEvidenceStore interface {
	ListStageEvidence(ctx context.Context, id string, firstRevision int) ([]TimelineEvent, error)
}

type stepOrigin struct {
	run        *StageRun
	index      int
	start, end int64
}

type stepHistory struct {
	origins   map[string]*stepOrigin
	changes   map[int]*Intervention
	replans   map[int]int64
	outputs   [][]TimelineEvent
	lastStart int
}

// Work from the last completion of each step, not the last Do. An output
// refresh keeps CompletedAt and does not replace the original contributor.
func indexStepHistory(item *Requirement, events []TimelineEvent) (stepHistory, error) {
	h := stepHistory{origins: map[string]*stepOrigin{}, changes: map[int]*Intervention{}, replans: map[int]int64{}, outputs: make([][]TimelineEvent, len(item.Steps))}
	for i := range item.StageRuns {
		r := &item.StageRuns[i]
		if r.ID == "" || h.origins[r.ID] != nil {
			return h, fmt.Errorf("%w: 阶段标识无效或重复", ErrConflict)
		}
		h.origins[r.ID] = &stepOrigin{run: r, index: i}
	}
	for i := range item.Interventions {
		c := &item.Interventions[i]
		h.changes[c.FromRevision] = c
	}
	for _, e := range events {
		o := h.origins[e.StageRunID]
		switch e.Kind {
		case "step.completed", "step.progress":
			if e.Kind == "step.progress" && e.StepStatus != "done" {
				continue
			}
			if e.StepIndex < 0 || e.StepIndex >= len(h.outputs) {
				return h, fmt.Errorf("%w: 产出事件缺少有效步骤", ErrConflict)
			}
			if e.Kind == "step.completed" {
				h.outputs[e.StepIndex] = nil
			}
			h.outputs[e.StepIndex] = append(h.outputs[e.StepIndex], e)
		case "stage.replan":
			if e.Actor == "runtime" && o != nil && o.run.Revision == e.Revision {
				h.replans[e.Revision] = e.Sequence
			}
		default:
			if o == nil || o.run.Stage != "do" {
				continue
			}
			if e.Actor != "runtime" || e.TurnID != o.run.TurnID || e.Revision != o.run.Revision {
				o.start = -1
			} else if e.Kind == "turn.started" {
				h.lastStart = max(h.lastStart, e.Revision)
				if o.start != 0 {
					o.start = -1
				} else {
					o.start = e.Sequence
				}
			} else if o.end == 0 {
				o.end = e.Sequence
			}
		}
	}
	return h, nil
}

func (h stepHistory) verify(item *Requirement, index int) error {
	step, events := item.Steps[index], h.outputs[index]
	if step.CompletedAt <= 0 || step.Index != index || step.Status != "done" || len(events) == 0 || events[0].Kind != "step.completed" ||
		events[0].Revision < 1 || events[0].Revision > item.ExecutionRevision || item.ExecutionRevision-events[0].Revision > len(h.replans) {
		return fmt.Errorf("%w: 缺少完成记录", ErrConflict)
	}
	var output string
	matches := func(s Step) bool {
		return s.ID == step.ID && s.Index == index && s.Status == "done" && s.CompletedAt == step.CompletedAt &&
			strings.TrimSpace(s.OutputSummary) != "" && strings.HasSuffix(output, "\n产出："+truncateRunes(s.OutputSummary, ProgressSummaryLimit))
	}
	var seq int64
	for rev := events[0].Revision; ; rev++ {
		for len(events) > 0 && events[0].Revision == rev {
			e := events[0]
			events = events[1:]
			o := h.origins[e.StageRunID]
			if o == nil || o.run.Stage != "do" || o.run.Revision != rev || o.run.TurnID != e.TurnID || e.Actor != "worker" || e.StepStatus != "done" ||
				e.At < step.CompletedAt || e.Sequence <= seq || o.start <= 0 || o.start >= e.Sequence ||
				(o.end == 0 && (o.run.ID != item.ActiveStageRunID || o.run.Status != "running")) || o.end != 0 && e.Sequence >= o.end ||
				!strings.HasPrefix(e.Message, fmt.Sprintf("步骤 %d · ", index+1)) {
				return fmt.Errorf("%w: 产出不属于对应 Do 执行轮次", ErrConflict)
			}
			if err := o.run.verifyIdentity(); err != nil {
				return err
			}
			if _, err := item.sessionOriginAt(o.index); err != nil {
				return err
			}
			if active := item.activeRun(); active != nil && active.Stage == "review" && o.run.sharesExecution(active) {
				return fmt.Errorf("%w: 审核会话、轮次或线程与原实施者重叠", ErrConflict)
			}
			if rev == item.ExecutionRevision && o.run.Requested != item.Workflow.Do {
				return fmt.Errorf("%w: 本修订 Do 配置不一致", ErrConflict)
			}
			if strings.Contains(e.Message, "\n产出：") {
				output = e.Message
			}
			seq = e.Sequence
		}
		if rev == item.ExecutionRevision {
			break
		}
		c := h.changes[rev]
		// Another Plan can be requested before a Do has received the previous
		// guidance. The first actual Do start must apply all pending entries.
		if c == nil || c.ToRevision != rev+1 || c.Type != "rework" || !(c.Status == "applied" || c.Status == "pending" && h.lastStart < c.ToRevision) || c.TargetStepIndex <= index ||
			len(c.PreviousSteps) <= index || !matches(c.PreviousSteps[index]) || h.replans[rev] <= seq {
			return fmt.Errorf("%w: 修订 %d 的保留产出与纠偏记录不一致", ErrConflict, rev)
		}
		seq = h.replans[rev]
	}
	if len(events) != 0 || !matches(step) {
		return fmt.Errorf("%w: 当前产出与原始执行记录不一致", ErrConflict)
	}
	return nil
}

// A partial replan verifies every retained step. A resume or settlement
// verifies all done steps, including non-contiguous ones. Replanning from
// zero never needs an old worker's missing identity to be reconstructed.
func (s *Service) verifyContributors(ctx context.Context, item *Requirement, prefix int) error {
	return s.checkContributors(ctx, item, prefix, nil)
}

// Only an explicit read-only inspection continues past the first bad step.
// All mutation paths retain the original fail-fast behavior.
func (s *Service) checkContributors(ctx context.Context, item *Requirement, prefix int, inspection *StageEvidenceInspection) error {
	if item.Workflow == nil || prefix == 0 {
		return nil
	}
	var h stepHistory
	var firstFailure error
	for i, st := range item.Steps {
		if prefix >= 0 && i >= prefix || prefix < 0 && st.Status != "done" {
			continue
		}
		if h.origins == nil {
			store, ok := s.store.(stageEvidenceStore)
			if !ok {
				return ErrUnavailable
			}
			// A full replan discards every earlier output. Do not let the
			// volume of superseded history exhaust the new evidence budget.
			first := 1
			for _, c := range item.Interventions {
				if c.Type == "rework" && c.TargetStepIndex == 0 && c.ToRevision <= item.ExecutionRevision {
					first = max(first, c.ToRevision)
				}
			}
			events, err := store.ListStageEvidence(ctx, item.ID, first)
			if err != nil {
				return err
			}
			h, err = indexStepHistory(item, events)
			if err != nil {
				return err
			}
		}
		if inspection != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err := h.verify(item, i); err != nil {
			if firstFailure == nil {
				firstFailure = item.stageEvidenceError(fmt.Errorf("步骤 %d：%w", i+1, err), "请从该步或更早步骤重新规划")
			}
			if inspection == nil || !inspection.addStep(i, err) {
				return firstFailure
			}
		}
	}
	return firstFailure
}

// Terminal cards reject stage controls. Inspecting their history does not
// reopen the card or turn a stored delivery receipt into identity evidence.
func (item *Requirement) stageEvidenceError(err error, advice string) error {
	if item.Status == StatusDone || item.Status == StatusArchived {
		advice = "请只读核对原轮次记录；已完成或归档的需求不能直接重新规划"
	}
	return fmt.Errorf("%w；%s", err, advice)
}

// A new Plan may already carry outputs retained from a previous revision.
func (s *Service) verifyStageEvidence(ctx context.Context, item *Requirement, completed bool) error {
	return s.checkStageEvidence(ctx, item, completed, nil)
}

func (s *Service) checkStageEvidence(ctx context.Context, item *Requirement, completed bool, inspection *StageEvidenceInspection) error {
	if item.Workflow == nil {
		return nil
	}
	if err := item.verifyStageChain(completed); err != nil {
		return item.stageEvidenceError(err, "请核对原执行记录或从第一步重新规划")
	}
	return s.checkContributors(ctx, item, -1, inspection)
}

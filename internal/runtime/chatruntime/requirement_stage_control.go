package chatruntime

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

func stageControlMismatch() error {
	return NewError("requirement_stage_turn_mismatch", http.StatusConflict, nil)
}

// A resumed stage can reuse the session and native thread. Neither identifies
// the turn being stopped. Freeze the submission and both turn generations.
type stageControlTarget struct {
	submit, turn, run, thread, native string
	priorTurn, priorNative            string
}

func stageControlFor(s *Session, cmd *Command) (stageControlTarget, error) {
	var target stageControlTarget
	if s == nil || cmd == nil || cmd.SessionID != s.SessionID || cmd.Type != "turn.submit" || cmd.Status != "completed" ||
		requirementStage(s) == nil || s.ProjectPath == "" || s.ExecutionAccountRef == "" {
		return target, stageControlMismatch()
	}
	b := s.RuntimeBinding
	obs, _ := b["requirementStageObserved"].(map[string]any)
	target.submit = cmd.CommandID
	target.turn, _ = cmd.Result["turnId"].(string)
	target.run, _ = cmd.Result["runId"].(string)
	target.thread, _ = b["nativeSessionId"].(string)
	target.native, _ = b["stageNativeTurnId"].(string)
	if target.submit == "" || target.turn == "" || target.run == "" || target.thread == "" ||
		obs["accountRef"] != s.ExecutionAccountRef || obs["threadId"] != target.thread ||
		requirementStage(s)["accountRef"] != s.ExecutionAccountRef {
		return target, stageControlMismatch()
	}
	// Rejected resume never reached turn/start. Retain the previous thread's
	// proof separately, not as an observation or cancellation capability for
	// this turn. checkStageTerminal must confirm the precise local rejection.
	if obs["turnId"] != target.turn {
		prior, _ := obs["turnId"].(string)
		if s.ActiveTurn != nil || prior == "" || prior != b["stageCanonicalTurnId"] || target.native == "" {
			return target, stageControlMismatch()
		}
		target.priorTurn, target.priorNative, target.native = prior, target.native, ""
		return target, nil
	}
	// The only possible use of an unanchored thread is a read-only check
	// after a proven pre-start rejection. Never grant a live interrupt.
	if s.ActiveTurn == nil && target.native == "" && asString(b["stageCanonicalTurnId"]) == "" {
		return target, nil
	}
	if target.native == "" || b["stageCanonicalTurnId"] != target.turn {
		return target, stageControlMismatch()
	}
	if a := s.ActiveTurn; a != nil && (a.TurnID != target.turn || a.RunID != target.run || a.NativeTurnID != target.native) {
		return target, stageControlMismatch()
	}
	return target, nil
}

func (target stageControlTarget) interruptID() string {
	return target.submit + ":interrupt:" + target.native
}

func (target stageControlTarget) payload() map[string]any {
	return map[string]any{
		"submissionCommandId": target.submit, "expectedTurnId": target.turn, "expectedRunId": target.run,
		"expectedNativeThreadId": target.thread, "expectedNativeTurnId": target.native,
	}
}

// StageInterruptInput never consumes an idempotency key before native startup.
// Callers may wait for the anchor of this submission, not a new active turn.
func StageInterruptInput(s *Session, submit *Command) (map[string]any, error) {
	if s == nil || submit == nil || s.ActiveTurn == nil || s.ActiveTurn.TurnID != submit.Result["turnId"] || s.ActiveTurn.RunID != submit.Result["runId"] {
		return nil, stageControlMismatch()
	}
	if s.ActiveTurn.NativeTurnID == "" || s.RuntimeBinding["stageCanonicalTurnId"] != s.ActiveTurn.TurnID ||
		s.RuntimeBinding["stageNativeTurnId"] != s.ActiveTurn.NativeTurnID {
		return nil, nil
	}
	target, err := stageControlFor(s, submit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"type": "turn.interrupt", "commandId": target.interruptID(), "payload": target.payload()}, nil
}

// Compare the driver's original claim (or the caller's snapshot) with the
// durable session. Do not put the frozen instructions in a control command.
func matchStageClaim(s, original *Session) error {
	if original == nil || requirementStage(original) == nil || !CanonicalJSONEquals(requirementStage(s), requirementStage(original)) {
		return stageControlMismatch()
	}
	return checkStageTarget(s, CreateSessionInput{SessionID: original.SessionID, Provider: original.Provider,
		ExecutionAccountRef: original.ExecutionAccountRef, ProjectPath: original.ProjectPath})
}

// Run in the mailbox, before publishing even a request to interrupt. A
// rehydrated run has no in-memory submission ID; the durable receipt is required
// in both cases.
func (t *TurnLifecycle) checkInterrupt(ctx context.Context, run *activeRun, cmd *Command) error {
	sess, err := t.store.RequireSession(ctx, t.sessionID)
	if err != nil {
		return err
	}
	driver, codex := t.driver.(*CodexSessionDriver)
	if !stageOwnedSession(sess) && !(codex && stageOwnedSession(driver.session)) {
		return nil
	}
	if !codex || cmd.SessionID != sess.SessionID {
		return stageControlMismatch()
	}
	target, err := driver.stageInterruptTarget(ctx, sess, run.TurnID, run.RunID)
	if err != nil {
		return err
	}
	if run.SubmissionCommandID != "" && run.SubmissionCommandID != target.submit || !target.matchesInterrupt(cmd, sess.SessionID) {
		return stageControlMismatch()
	}
	return ctx.Err()
}

func (target stageControlTarget) matchesInterrupt(cmd *Command, sid string) bool {
	return cmd != nil && cmd.SessionID == sid && cmd.Type == "turn.interrupt" && target.native != "" &&
		cmd.CommandID == target.interruptID() && CanonicalJSONEquals(cmd.Payload, target.payload())
}

// A phase change owns state, not the native anchor or usage. Between the
// lifecycle's read and this transaction the driver can commit turn/start,
// metrics or a replacement. Never overwrite those facts with a snapshot.
func (s *Store) stagePhaseTx(ctx context.Context, tx *sql.Tx, sess *Session, state string, next *ActiveTurn, event EventDraft) (*ActiveTurn, error) {
	current := sess.ActiveTurn
	if current == nil || next == nil || current.TurnID == "" || current.RunID == "" ||
		event.TurnID != current.TurnID || event.RunID != current.RunID ||
		next.TurnID != current.TurnID || next.RunID != current.RunID || next.State != state ||
		event.Payload["state"] != state || event.Source != sessionEventSource(sess) ||
		next.NativeTurnID != "" && next.NativeTurnID != current.NativeTurnID {
		return nil, stageControlMismatch()
	}
	switch event.Type {
	case "turn.started":
		if sess.State != "starting" || state != "running" || current.InterruptRequested || next.InterruptRequested {
			return nil, stageControlMismatch()
		}
	case "turn.interrupt.requested":
		// An interrupt must present the exact native generation itself. Never
		// complete a stale or empty stop request with a more recent anchor.
		if state != "interrupting" || !next.InterruptRequested {
			return nil, stageControlMismatch()
		}
		if err := s.checkStageInterruptTx(ctx, tx, sess, next, event); err != nil {
			return nil, err
		}
	case "turn.phase.changed": // rollback of a rejected interrupt
		if sess.State != "interrupting" || !current.InterruptRequested || state != "running" ||
			next.InterruptRequested || next.NativeTurnID == "" {
			return nil, stageControlMismatch()
		}
	default:
		return nil, stageControlMismatch()
	}
	merged := CloneActiveTurn(current)
	merged.State, merged.InterruptRequested = state, next.InterruptRequested
	return merged, nil
}

func (s *Store) checkStageInterruptTx(ctx context.Context, tx *sql.Tx, sess *Session, next *ActiveTurn, event EventDraft) error {
	cmd, err := s.Commands.getTx(ctx, tx, asString(event.Payload["interruptCommandId"]))
	if err != nil {
		return err
	}
	if cmd == nil || cmd.Status != "accepted" {
		return stageControlMismatch()
	}
	submit, err := s.Commands.getTx(ctx, tx, asString(cmd.Payload["submissionCommandId"]))
	if err != nil {
		return err
	}
	target, err := stageControlFor(sess, submit)
	if err != nil || target.turn != next.TurnID || target.run != next.RunID || target.native != next.NativeTurnID || !target.matchesInterrupt(cmd, sess.SessionID) {
		return stageControlMismatch()
	}
	return nil
}

func (d *CodexSessionDriver) stageInterruptTarget(ctx context.Context, sess *Session, turn, run string) (stageControlTarget, error) {
	if sess.ActiveTurn == nil || matchStageClaim(sess, d.session) != nil {
		return stageControlTarget{}, stageControlMismatch()
	}
	submit, err := d.store.Store().FailedTurns.FindSubmission(ctx, sess.SessionID, turn)
	if err != nil {
		return stageControlTarget{}, err
	}
	target, err := stageControlFor(sess, submit)
	if err != nil || target.turn != turn || target.run != run || target.native == "" {
		return stageControlTarget{}, stageControlMismatch()
	}
	return target, nil
}

// An interrupt flag is not authority to stop a recovered thread. Require the
// same accepted stop as well as the submission, including native generation.
func (d *CodexSessionDriver) recoverStageInterrupt(ctx context.Context, tc DriverTurnContext) error {
	sess, err := d.store.RequireSession(ctx, tc.SessionID)
	if err != nil {
		return err
	}
	target, err := d.stageInterruptTarget(ctx, sess, tc.TurnID, tc.RunID)
	if err != nil {
		return err
	}
	cmd, err := d.store.GetCommand(ctx, target.interruptID())
	if err != nil {
		return err
	}
	if !sess.ActiveTurn.InterruptRequested || !target.matchesInterrupt(cmd, sess.SessionID) {
		return stageControlMismatch()
	}
	// BeginRestartRecovery converts an in-flight command to this specific
	// failure. No other failed command may be replayed.
	confirmed := cmd.Status == "completed" && cmd.Result["turnId"] == tc.TurnID && cmd.Result["runId"] == tc.RunID && cmd.Result["state"] == "interrupting"
	if !confirmed && !(cmd.Status == "failed" && cmd.Result["code"] == "chat_command_interrupted_by_restart") {
		return stageControlMismatch()
	}
	tc.Command = cmd
	return d.InterruptTurn(ctx, tc)
}

// With parallel launches the server can acknowledge turn/start before that
// turn is interruptible. Retry only its explicit no-op rejection, within the
// original command. A timeout, lost connection or changed owner is not a retry.
func (d *CodexSessionDriver) interruptStageTurn(ctx context.Context, active *codexActiveTurn, tc DriverTurnContext) error {
	active.mu.Lock()
	handle := active.binding
	active.mu.Unlock()
	if _, scoped := d.client.(codexScopedTurnClient); scoped {
		var err error
		ctx, err = handle.pinReadyConnection(ctx)
		if err != nil {
			return err
		}
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		sess, err := d.store.RequireSession(ctx, tc.SessionID)
		if err != nil {
			return err
		}
		target, err := d.stageInterruptTarget(ctx, sess, tc.TurnID, tc.RunID)
		if err != nil {
			return err
		}
		if !target.matchesInterrupt(tc.Command, tc.SessionID) || active.tc.Command != nil && active.tc.Command.CommandID != target.submit {
			return stageControlMismatch()
		}
		who := d.client.GetVerifiedAccountIdentity()
		thread, native := active.nativeAnchor()
		if who == nil || !who.Verified || who.AccountRef != sess.ExecutionAccountRef || thread != target.thread || native != target.native ||
			handle != nil && (handle.threadID != thread || !handle.registration.active.Load()) {
			return stageControlMismatch()
		}
		d.mu.Lock()
		current := !d.disposed && d.active == active
		d.mu.Unlock()
		if !current || active.isSettled() {
			return NewError("chat_turn_not_active", http.StatusConflict, nil)
		}
		active.requestCancel()
		_, err = d.client.Request(ctx, "turn/interrupt", BuildCodexTurnInterruptParams(thread, native))
		rpc, ok := AsRuntimeError(err)
		if !ok || attempt >= 5 || rpc.Code != "codex_app_server_rpc_error" || rpc.Message != "codex app-server rpc -32600: no active turn to interrupt" {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-active.settledCh:
			return err
		case <-time.After((40 * time.Millisecond) << attempt):
		}
	}
}

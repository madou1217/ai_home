'use strict';

const { isDeepStrictEqual } = require('node:util');
const { controlDigest, reconciledFailure } = require('./requirements-stage-controls');
const { auditReplans } = require('./requirements-stage-replans');
const { checkStageOwner, executionEvent } = require('./requirements-stage-ownership');

const present = (text) => typeof text === 'string' && text.trim() !== '';
const objectId = (text) => typeof text === 'string' && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(text);
const stages = ['plan', 'do', 'review'];
const starts = new Set(['stage.claimed', 'stage.resume', 'stage.retry-review']);
const ends = new Set(['stage.completed', 'stage.paused', 'stage.failed', 'stage.blocked', 'stage.cancelled',
  'stage.outcome_unknown', 'loop.continue', 'loop.waiting']);

// Return only schema keys, never data from another account or turn.
function identityGap(run) {
  const { requested, resolved, observed } = run;
  for (const key of ['sessionId', 'turnId', 'nativeThreadId']) {
    if (!present(run[key])) return key;
  }
  const keys = ['provider', 'accountRef', 'model', 'reasoningEffort'];
  if (requested?.provider !== 'codex' || keys.some((key) => !present(requested[key]))) return 'requested';
  for (const source of ['resolved', 'observed']) {
    if (!present(run[source]?.evidenceSource)) return `${source}.evidenceSource`;
    const key = keys.find((field) => run[source][field] !== requested[field]);
    if (key) return `${source}.${key}`;
  }
  if (requested.serviceTier !== resolved.serviceTier) return 'resolved.serviceTier';
  // The native protocol can omit the default tier, not an explicit fast tier.
  if (requested.serviceTier === 'fast' && ['fast', 'priority'].includes(observed.serviceTier)) return '';
  if (requested.serviceTier === 'default' && [undefined, '', 'default'].includes(observed.serviceTier)) return '';
  return 'observed.serviceTier';
}

function permissionsMatch({ stage, observed }) {
  if (!observed) return false;
  const { sandbox, approvalPolicy, networkAccess } = observed;
  if (stage !== 'do') return sandbox === 'readOnly' && approvalPolicy === 'never' && networkAccess === false;
  return (sandbox === 'dangerFullAccess' && approvalPolicy === 'never')
    || (sandbox === 'workspaceWrite' && approvalPolicy === 'untrusted');
}

function reviewRetry(parent, run) {
  // Unlike a normal dispatch, validateStageRestart requires the previous
  // native tier to be explicit. A missing thread is not an independent one.
  if (run.stage !== 'review' || !['blocked', 'failed'].includes(parent.status) || parent.verdict
    || identityGap(parent) || !permissionsMatch(parent) || !present(parent.observed.serviceTier)
    || run.sessionId === parent.sessionId || run.nativeThreadId === parent.nativeThreadId) return false;
  if (!Array.isArray(parent.controlReceipts)) return false;
  const receipts = parent.controlReceipts.filter((r) => r?.action === 'retry-review');
  if (receipts?.length !== 1 || receipts[0].resultRunId !== run.id || !present(receipts[0].requestId)) return false;
  return controlDigest({ expectedRevision: parent.revision, expectedSnapshotSha: parent.candidateSha,
    requestId: receipts[0].requestId }) === receipts[0].digest;
}

function resumeReceipt(parent, run) {
  if (!Array.isArray(parent.controlReceipts)) return false;
  const receipts = parent.controlReceipts.filter((r) => r?.action === 'resume');
  const receipt = receipts[0];
  if (receipts.length !== 1 || receipt.resultRunId !== run.id || !present(receipt.requestId)) return false;
  const { instruction = '' } = run;
  if (typeof instruction !== 'string' || instruction.length > 16000 || Buffer.byteLength(receipt.requestId) > 160
    || parent.controlReceipts.some((r) => r !== receipt && r?.requestId === receipt.requestId)) return false;
  const length = Array.from(instruction).length;
  if (length > 8000) return false;
  // When omitted, the service generates requestId AFTER hashing the body.
  const requestId = receipt.requestId === 'resume_' + receipt.digest ? undefined : receipt.requestId;
  const matches = (text) => controlDigest({ expectedRevision: parent.revision,
    instruction: text || undefined, requestId }) === receipt.digest;
  if (receipt.instructionFormat !== undefined) {
    return receipt.instructionFormat === 'raw-v1' && matches(instruction);
  }
  if (matches(instruction)) return true;
  // Older ControlStage stored strings.TrimSpace(in.Instruction) after hashing
  // the original input. Only reconstruct a single final LF/CRLF on a possible
  // legacy projection; the complete original digest must still match exactly.
  if (/^\p{White_Space}|\p{White_Space}$/u.test(instruction)) return false;
  return (length < 8000 && matches(instruction + '\n'))
    || (length <= 7998 && matches(instruction + '\r\n'));
}

// Each dispatch appends a run. Resuming a paused turn keeps its session;
// retrying a failed review must use a different session for the same commit.
function validHandoff(run, prior, start) {
  const parent = prior?.run;
  if (!objectId(run.inputBoundarySha) || (run.inputBoundaryParent && !objectId(run.inputBoundaryParent))
    || run.parentRunId !== parent?.id) return false;
  const sameRevision = parent?.revision === run.revision;
  const repeated = sameRevision && parent.stage === run.stage;
  if (run.attempt !== (repeated ? parent.attempt + 1 : 1)) return false;
  // A fresh Plan on a sibling's updated tree increments the attempt but
  // starts a new dispatch. Only resumptions, retries and loops advance it.
  if (!Number.isSafeInteger(run.generation) || run.generation < 1
    || run.generation !== (start === 'stage.claimed' ? 1 : parent?.generation + 1)) return false;
  if (!parent) return run.stage === 'plan' && start === 'stage.claimed';
  // Only a fresh read-only Plan after a sibling delivery can replace the
  // input tree. An ordinary replan uses the exact previous exit boundary.
  if (repeated && run.stage === 'plan' && start === 'stage.claimed' && parent.status === 'completed') {
    return objectId(run.inputBoundaryParent) && run.inputBoundaryParent !== parent.inputBoundaryParent;
  }
  // Like continuationBoundary, a Do which never started has no exit
  // authority. A started Do must bind its exit to its own canonical turn.
  const useExit = parent.stage === 'do' ? !!parent.turnId : !!parent.boundarySha;
  if (parent.stage === 'do' && useExit && parent.boundaryTurnId !== parent.turnId) return false;
  const sha = useExit ? parent.boundarySha : parent.inputBoundarySha;
  const base = useExit ? parent.boundaryParent : parent.inputBoundaryParent;
  if (run.inputBoundarySha !== sha || run.inputBoundaryParent !== base) return false;
  if (!sameRevision) return run.revision === parent.revision + 1 && run.stage === 'plan'
    && start === 'stage.claimed' && prior.last?.kind === 'stage.replan';
  if (!repeated) return start === 'stage.claimed' && parent.status === 'completed'
    && stages.indexOf(run.stage) === stages.indexOf(parent.stage) + 1;
  if (!isDeepStrictEqual(run.requested, parent.requested) || run.candidateSha !== parent.candidateSha
    || (run.turnId && run.turnId === parent.turnId)) return false;
  if (start === 'stage.retry-review') return reviewRetry(parent, run);
  const resumableBlocked = parent?.status === 'blocked' && parent.stage !== 'review'
    && !parent.controlIntent && present(parent.sessionId)
    && ['原生阶段中断或无法继续', '原生最终输出缺少有效结构化方案、结论或匹配的固定 SHA'].includes(parent.blockedReason);
  const resume = start === 'stage.resume' && (parent?.status === 'paused' || resumableBlocked) && resumeReceipt(parent, run);
  const auto = start === 'loop.continue' && parent.status === 'completed' && parent.stage === 'do';
  if (!resume && !auto) return false;
  return present(parent.sessionId) && run.sessionId === parent.sessionId
    && (!run.nativeThreadId || run.nativeThreadId === parent.nativeThreadId);
}

// The first stop closes the execution window. Cancelling an already stopped
// run or pausing a deferred continuation changes status, not that boundary.
function terminalMatches(run, terminals, recovered) {
  const [end, ...controls] = terminals;
  if (!end || terminals.some((e) => e.actor !== 'runtime' || e.turnId !== run.turnId)) return false;
  if (end.kind === 'stage.outcome_unknown') return !controls.length && (recovered || run.status === 'outcome_unknown');
  let status = end.kind.slice('stage.'.length);
  if (end.kind === 'loop.continue' || end.kind === 'loop.waiting') {
    if (run.stage !== 'do') return false;
    if (end.kind === 'loop.continue' && !/^loop_[0-9a-f]{64}$/.test(end.id)) return false;
    status = end.kind === 'loop.continue' && run.status === 'completed' ? 'completed' : 'paused';
  }
  if (status === 'paused' && end.kind === 'loop.continue' && controls[0]?.kind === 'stage.paused') controls.shift();
  if (status === 'paused' && controls[0]?.kind === 'stage.cancelled') {
    controls.shift();
    status = 'cancelled';
  }
  return !controls.length && status === run.status;
}

function stageWindow(run, entries, prior, field, check, change, firstInput) {
  const claims = entries.filter((e) => starts.has(e.kind));
  const terminals = entries.filter((e) => ends.has(e.kind));
  // Immediate automatic continuation atomically records the parent's loop
  // decision AND the next Do. It does not write a second claim event.
  const auto = claims.length === 0 && prior?.last?.kind === 'loop.continue';
  const start = auto ? prior.last : claims[0];
  const end = terminals[0];
  const last = entries.at(-1);
  check(validHandoff(run, prior, start?.kind), 'stage_handoff_invalid', field);
  checkStageOwner(run, start, end, entries, field, check);
  const active = run.status === 'queued' || run.status === 'running';
  const held = terminals.some((e) => e.kind === 'stage.outcome_unknown');
  const recovered = held && terminals.length === 1 && !identityGap(run) && permissionsMatch(run)
    && reconciledFailure(run, entries, end, change, firstInput);
  if (held || run.unconfirmed || run.recovery || run.status === 'outcome_unknown') {
    check(recovered, run.status === 'outcome_unknown' ? 'stage_outcome_unconfirmed' : 'stage_recovery_invalid', field);
  }
  check((auto || (claims.length === 1 && start === entries[0])) && start?.actor === 'runtime'
    && (active ? !terminals.length : terminalMatches(run, terminals, recovered) && start.sequence < end.sequence)
    && (!prior || prior.last?.sequence < entries[0]?.sequence)
    && entries.every((e) => e.stage === run.stage && e.revision === run.revision),
  'stage_events_incomplete', field);
  const turns = entries.filter((e) => e.kind === 'turn.started');
  const turn = turns[0];
  if (run.stage === 'plan') check(!run.boundarySha && !run.boundaryParent, 'stage_plan_boundary_invalid', field);
  if (run.stage === 'do' && !run.turnId) {
    check(!run.boundarySha && !run.boundaryParent && !run.boundaryTurnId && !turns.length,
      'stage_exit_unbound', field + '.boundarySha');
  }
  if (run.stage === 'do' && run.turnId && !active && run.status !== 'outcome_unknown') {
    check(turns.length === 1 && turn.actor === 'runtime' && turn.turnId === run.turnId
      && start?.sequence < turn.sequence && turn.sequence < end?.sequence, 'stage_turn_missing', field);
    check(objectId(run.boundarySha) && run.boundaryTurnId === run.turnId
      && run.boundaryParent === run.inputBoundaryParent, 'stage_exit_missing', field);
  }
  if (run.stage === 'review') {
    check(run.candidateSha === run.inputBoundarySha && run.boundarySha === run.candidateSha
      && run.boundaryParent === run.inputBoundaryParent, 'stage_candidate_mismatch', field);
  }
  return { run, start, end, turn, last, field, active };
}

function auditStages(item, runs, events, evidence, check) {
  if (!Array.isArray(runs) || !runs.length) {
    check(false, 'stage_runs_missing', 'runs');
    return;
  }
  const entries = new Map();
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i];
    if (!e.stageRunId) {
      check(!e.kind.startsWith('stage.') && !executionEvent(e.kind), 'stage_event_unbound', 'events');
      continue;
    }
    if (!entries.has(e.stageRunId)) entries.set(e.stageRunId, []);
    entries.get(e.stageRunId).push(e);
  }
  const windows = new Map();
  const current = new Map();
  const changes = new Map(evidence.changes.map((c) => [c.toRevision, c]));
  let prior;
  for (const [i, run] of runs.entries()) {
    const field = `runs[${i}]`;
    if (!present(run?.id) || windows.has(run.id) || !stages.includes(run.stage)
      || !Number.isSafeInteger(run.revision) || run.revision < 1 || run.revision > item.executionRevision) {
      check(false, 'stage_run_invalid', field);
      return;
    }
    const firstInput = run.recovery && !run.inputBoundaryParent && (i <= 1 || run.stage === 'plan') && {
      item, prior: runs.slice(0, i), sources: evidence.sources,
      planIdentity: runs.slice(0, i).every((r) => r.status === 'completed' && !identityGap(r) && permissionsMatch(r)),
    };
    prior = stageWindow(run, entries.get(run.id) || [], prior, field, check, changes.get(run.revision + 1), firstInput);
    windows.set(run.id, prior);
    if (prior.active) check(run.id === item.activeStageRunId && run === runs.at(-1), 'stage_still_active', field);
    if (run.revision === item.executionRevision) current.set(run.stage, prior);
  }
  check([...entries.keys()].every((id) => windows.has(id)), 'stage_runs_incomplete', 'runs');
  auditReplans(item, [...windows.values()], entries, evidence.changes, check, evidence.sources);
  for (const change of evidence.changes) {
    if (!change.worktree) continue;
    const before = runs.filter((run) => run.revision === change.fromRevision);
    check(before.length && before.every((run) => run.stage === 'plan') && !identityGap(before.at(-1)) && permissionsMatch(before.at(-1)),
      'stage_worktree_invalid', 'interventions');
  }
  const { snapshot, approval, loop, steps } = evidence;
  for (const [e, { field, completedAt }] of steps) {
    const w = windows.get(e.stageRunId);
    check(w?.run.stage === 'do' && w.run.revision === e.revision && w.run.turnId === e.turnId
      && w.turn?.sequence < e.sequence && e.sequence < w.end?.sequence
      && (e.kind !== 'step.completed' || w.turn.at <= completedAt), 'stage_step_origin_missing', field);
    // Historical contributors may be paused and may legitimately have used
    // another account. Compare them to their own dispatch, not today's spec.
    if (w) {
      const gap = identityGap(w.run);
      check(!gap && permissionsMatch(w.run), 'stage_step_identity_unverified', `${field} (${w.field}.${gap || 'observed'})`);
    }
  }
  const p = current.get('plan');
  const d = current.get('do');
  const r = current.get('review');
  if (!p || !d || !r || r !== prior || r.run.id !== item.activeStageRunId || item.activeStage !== 'review'
    || item.activeStageStatus !== r.run.status) {
    check(false, 'stage_approval_missing', 'activeStageRunId');
    return;
  }
  // A negative verdict still has a verifiable author, candidate and timeline.
  // Never interpret an active review (or its projection) as a verdict.
  const { status, verdict } = r.run;
  if (r.active && !verdict && !r.run.controlIntent && !r.end && item.status === status) {
    check(false, 'stage_review_pending', r.field + '.status');
  } else if (status === 'completed' && verdict === 'changes_requested') {
    check(false, 'stage_changes_requested', r.field + '.verdict');
  } else {
    check(status === 'completed' && verdict === 'approve', 'stage_approval_missing', 'activeStageRunId');
  }
  check(!item.reviewVerdict || item.reviewVerdict === verdict, 'stage_verdict_mismatch', 'reviewVerdict');
  const selected = status === 'completed' ? [p, d, r] : [p, d];
  for (const { run, field, end } of selected) {
    check(run.status === 'completed' && present(run.outputSummary) && !run.controlIntent && !identityGap(run)
      && end?.kind === 'stage.completed' && end.at === run.updatedAt
      && end.message?.startsWith(`${run.stage} · ${run.outputSummary}`), 'stage_execution_mismatch', field);
    check(permissionsMatch(run), 'stage_permissions_unverified', field + '.observed');
  }
  for (const key of ['sessionId', 'turnId', 'nativeThreadId']) {
    const ids = selected.map(({ run }) => run[key]);
    if (status !== 'completed' && present(r.run[key])) ids.push(r.run[key]);
    check(ids.every(present) && new Set(ids).size === ids.length, 'stage_identity_not_independent', `runs.${key}`);
  }
  const work = d.run;
  check(work.sessionId === item.sessionId && work.turnId === item.turnId && item.assignedExecution === 'native'
    && work.requested?.accountRef === item.assignedAccountRef && work.requested?.provider === item.assignedProvider
    && work.requested?.model === item.assignedModel && work.requested?.reasoningEffort === item.assignedEffort
    && work.requested?.serviceTier === item.assignedServiceTier, 'stage_assignment_mismatch', 'assignedAccountRef');
  const { commitSha: sha, baseSha } = item.reviewSnapshot || {};
  check(work.boundarySha === sha && r.run.candidateSha === sha && (!work.boundaryParent || work.boundaryParent === baseSha),
    'stage_candidate_mismatch', 'reviewSnapshot.commitSha');
  check(p.end?.sequence < d.start?.sequence && d.end?.sequence < snapshot?.sequence
    && snapshot?.sequence < r.start?.sequence && (!approval || r.end?.sequence < approval.sequence),
  'stage_order_invalid', 'events');
  if (item.mode === 'loop') {
    check(loop?.stageRunId === work.id && loop.turnId === work.turnId && d.turn?.sequence < loop.sequence
      && loop.sequence < d.end?.sequence, 'stage_loop_missing', d.field);
  }
}

module.exports = { auditStages };

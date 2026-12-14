'use strict';

const { createHash } = require('node:crypto');

// Mirrors requirementstore/event_cursor.go. The cursor is an anchor, not a
// signature: it binds the export to a requirement, filter and boundary event.
function matchesCursor(raw, binding, event) {
  if (!event || typeof raw !== 'string') return false;
  const cursor = { v: 1, b: binding, s: event.sequence, e: event.id };
  return Buffer.from(JSON.stringify(cursor)).toString('base64url') === raw;
}

function readTimeline(id, head, check) {
  if (!head) {
    check(false, 'events_missing', 'events');
    return [];
  }
  const binding = createHash('sha256').update(JSON.stringify([id, 'raw', 'all', 'all', ''])).digest('hex');
  const older = head.older === undefined ? [] : head.older;
  if (!Array.isArray(older)) {
    check(false, 'event_pages_invalid', 'older');
    return [];
  }
  const pages = [head, ...older];
  const events = [];
  const seen = new Set();
  for (const [index, entry] of pages.entries()) {
    const field = index === 0 ? 'page' : `older[${index - 1}].page`;
    const info = entry?.page;
    const rows = entry?.events;
    const more = index < older.length;
    if (!info || entry.ok === false || !Array.isArray(rows) || !rows.length || rows.length > 500) {
      check(false, 'events_invalid', field);
      return [];
    }
    const valid = (entry.requirementId === undefined || entry.requirementId === id)
      && info.view === 'raw' && info.scope === 'all' && info.stage === 'all' && !info.runId
      && info.direction === 'before' && info.order === 'desc' && info.hasMore === more
      && Number.isInteger(info.limit) && info.limit >= rows.length && info.limit <= 500
      && matchesCursor(info.beforeCursor, binding, rows.at(-1))
      && (more ? info.nextCursor === info.beforeCursor && rows.length === info.limit : !info.nextCursor)
      && (index === 0 ? !entry.before && matchesCursor(info.afterCursor, binding, rows[0])
        : !info.afterCursor && entry.before === pages[index - 1].page.nextCursor);
    check(valid, index === 0 ? 'events_not_complete_raw_head' : 'event_page_chain_invalid', field);
    // Sequence is global; gaps are normal. Check across page boundaries too.
    for (const event of rows) {
      if (!event || event.requirementId !== id || typeof event.id !== 'string' || !event.id.trim()
        || typeof event.kind !== 'string' || !event.kind.trim()
        || !Number.isSafeInteger(event.at) || event.at < 1 || !Number.isSafeInteger(event.sequence)
        || event.sequence < 1 || event.sequence >= (events.at(-1)?.sequence ?? Infinity) || seen.has(event.id)) {
        check(false, 'event_identity_or_order_invalid', `events[${events.length}]`);
        return [];
      }
      seen.add(event.id);
      events.push(event);
    }
  }
  return events;
}

// Legacy records can omit turnId and can have multiple completed turns in a
// revision. The durable receipt id binds all four values (loop_execution.go).
function loopReceipt(item, current) {
  const key = [item.id, item.sessionId, item.turnId, item.executionRevision].join('\0');
  const id = 'loop_done_' + createHash('sha256').update(key).digest('hex');
  return current.find((e) => e.id === id && e.kind === 'loop.completed' && e.actor === 'runtime'
    && (!e.turnId || e.turnId === item.turnId));
}

function matchesOutput(event, output) {
  if (typeof output !== 'string' || !output.trim()) return false;
  const text = Array.from(output);
  const preview = text.length > 360 ? text.slice(0, 360).join('') + '…' : output;
  return event.message.endsWith('\n产出：' + preview);
}

// A retained step keeps its original completion time even if a later worker
// refreshes its output. Check each saved pre-rework version against the most
// recent output available *then*, not against today's summary.
function traceStep(item, index, history, changes, transitions, end) {
  const step = item.steps[index];
  let output = history[0];
  if (!step || output?.kind !== 'step.completed' || !Number.isSafeInteger(output.revision)
    || output.revision < 1 || output.revision > item.executionRevision
    || item.executionRevision - output.revision > transitions.size) return false;
  let i = 0;
  let lower = 0;
  for (let rev = output.revision; rev <= item.executionRevision; rev++) {
    while (i < history.length && history[i].revision === rev) {
      const e = history[i++];
      if (e.actor !== 'worker' || e.stepStatus !== 'done' || e.at < step.completedAt || e.sequence <= lower
        || e.sequence >= end || typeof e.message !== 'string' || !e.message.startsWith(`步骤 ${index + 1} · `)) return false;
      if (e.message.includes('\n产出：')) output = e;
      lower = e.sequence;
    }
    if (rev === item.executionRevision) break;
    const transition = transitions.get(rev + 1);
    if (!transition || transition.sequence <= lower || transition.sequence >= end) return false;
    lower = transition.sequence;
    const change = changes.get(rev + 1);
    if (!change) {
      if (item.workflow || item.mode !== 'loop' || transition.kind !== 'loop.continue') return false;
      continue;
    }
    if (change.status !== 'applied' || change.fromRevision !== rev || transition.kind === 'loop.continue') return false;
    if (change.type === 'clarify' && transition.kind === 'guidance.added') continue;
    const previous = change.previousSteps?.[index];
    if (!['correct', 'rework'].includes(change.type) || !(change.targetStepIndex > index)
      || previous?.status !== 'done' || previous.id !== step.id || previous.index !== index
      || previous.completedAt !== step.completedAt || !matchesOutput(output, previous.outputSummary)) return false;
  }
  return i === history.length && matchesOutput(output, step.outputSummary);
}

// A prefix can be kept at one handoff and replaced at the next. Check it
// when it crosses the boundary, before a later completion erases its origin.
function retainPrefix(steps, change, event, retained, check) {
  const target = change?.targetStepIndex;
  if (!Number.isSafeInteger(target) || target < 0 || target >= steps.length) return;
  for (let index = 0; index < target; index++) {
    const history = steps[index];
    const saved = change.previousSteps?.[index];
    const field = `interventions[${event.revision - 1}].previousSteps[${index}]`;
    const first = history[0];
    const previous = retained.get(first);
    const completedAt = saved?.completedAt;
    let valid = first?.kind === 'step.completed' && saved?.status === 'done'
      && Number.isSafeInteger(completedAt) && completedAt > 0 && completedAt <= change.createdAt
      && (!previous || previous.completedAt === completedAt);
    // A retained history only grows by done-progress events. Do not replay
    // earlier contributions once for every subsequent partial replan.
    let output = previous?.output;
    for (let i = previous?.through || 0; i < history.length; i++) {
      const e = history[i];
      valid &&= e.actor === 'worker' && e.stepStatus === 'done' && e.at >= completedAt && e.at <= change.createdAt
        && e.revision === event.revision && typeof e.message === 'string' && e.message.startsWith(`步骤 ${index + 1} · `);
      if (typeof e.message === 'string' && e.message.includes('\n产出：')) output = e;
      retained.set(e, { field, completedAt });
    }
    check(valid && output && matchesOutput(output, saved.outputSummary), 'stage_replan_prefix_mismatch', field);
    if (first) Object.assign(retained.get(first), { output, through: history.length });
  }
  // A reset suffix cannot be reused, even if the step IDs stay the same.
  for (let i = target; i < steps.length; i++) steps[i] = [];
}

function auditStepEvents(item, events, end, check) {
  const steps = item.steps.map(() => []);
  const changes = new Map((item.interventions || []).map((c) => [c.toRevision, c]));
  const transitions = new Map();
  const retained = new Map();
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i];
    if (e.kind === 'stage.replan' && item.workflow && e.actor === 'runtime') {
      transitions.set(e.revision + 1, e);
      retainPrefix(steps, changes.get(e.revision + 1), e, retained, check);
    }
    if (!item.workflow && e.actor === 'user' && ['correction.requested', 'guidance.added'].includes(e.kind)
      && e.stepIndex === changes.get(e.revision)?.targetStepIndex) transitions.set(e.revision, e);
    // Non-staged automatic continuation increments the revision before
    // persisting the event, except when a source gate defers it to resume.
    if (!item.workflow && e.kind === 'loop.continue' && e.actor === 'runtime' && /^loop_[a-f0-9]{64}$/.test(e.id)) {
      transitions.set(e.revision + (item.requirePublishedDependencies ? 1 : 0), e);
    }
    if (e.kind !== 'step.completed' && !(e.kind === 'step.progress' && e.stepStatus === 'done')) continue;
    if (!Number.isInteger(e.stepIndex) || !steps[e.stepIndex]) {
      check(false, 'step_index_invalid', 'events');
      continue;
    }
    if (e.kind === 'step.completed') {
      // saveReplan resets the suffix explicitly. A retained done step can
      // only receive step.progress until it too is reset.
      if (item.workflow) check(!steps[e.stepIndex].length, 'step_event_mismatch', `steps[${e.stepIndex}]`);
      steps[e.stepIndex] = [];
    }
    steps[e.stepIndex].push(e);
  }
  if (end) steps.forEach((history, index) => {
    check(traceStep(item, index, history, changes, transitions, end), 'step_event_mismatch', `steps[${index}]`);
    for (const e of history) retained.set(e, { field: `steps[${index}]`, completedAt: item.steps[index]?.completedAt });
  });
  return retained;
}

module.exports = { readTimeline, loopReceipt, auditStepEvents };

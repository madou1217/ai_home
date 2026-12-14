'use strict';

const { createHash } = require('node:crypto');

const present = (s) => typeof s === 'string' && s.trim() !== '';
const executionEvent = (kind) => /^(?:tool|step|turn|loop)\./.test(kind)
  || kind === 'progress' || kind === 'stage.observed' || kind === 'stage.running';

// Index the entire export before filtering the report. Remember both sides
// of a collision, without copying another card's identifiers into the output.
function stageOwnership(requirements, pages) {
  const owners = { id: new Map(), sessionId: new Map(), turnId: new Map(), nativeThreadId: new Map(),
    heldEventId: new Map(), heldRunId: new Map(), nativeTurnId: new Map() };
  const issues = new Map();
  function conflict({ card, field }) {
    if (!issues.has(card)) issues.set(card, new Set());
    issues.get(card).add(field);
  }
  function claim(key, value, card, field, owner) {
    if (!present(value)) return;
    const first = owners[key].get(value);
    if (!first) owners[key].set(value, { card, field, owner });
    else if (first.card !== card || first.owner !== owner) {
      conflict(first);
      conflict({ card, field });
    }
  }

  for (const [card, page] of pages) {
    if (!Array.isArray(page.runs)) continue;
    for (const [i, run] of page.runs.entries()) {
      if (!run) continue;
      const field = `runs[${i}]`;
      // Every attempt gets a new command and canonical turn, even on resume.
      claim('id', run.id, card, field + '.id', i);
      claim('turnId', run.turnId, card, field + '.turnId', i);
      claim('heldEventId', run.unconfirmed?.eventId, card, field + '.unconfirmed.eventId', i);
      claim('heldRunId', run.unconfirmed?.runId, card, field + '.unconfirmed.runId', i);
      claim('nativeTurnId', run.recovery?.nativeTurnId, card, field + '.recovery.nativeTurnId', i);
      // Within a card, session succession is checked against the actual
      // claim/resume events. A native thread cannot move to a new session.
      claim('sessionId', run.sessionId, card, field + '.sessionId', card);
      claim('nativeThreadId', run.nativeThreadId, card, field + '.nativeThreadId', run.sessionId);
      if (Array.isArray(run.subagents)) {
        for (const [j, child] of run.subagents.entries()) {
          claim('nativeThreadId', child?.threadId, card, `${field}.subagents[${j}].threadId`, run.sessionId);
        }
      }
    }
  }
  // References are not ownership claims. Compare them only after all runs
  // are indexed, including those from unselected cards and older pages.
  function reference(key, value, card, field) {
    const first = owners[key].get(value);
    if (first && first.card !== card) {
      conflict(first);
      conflict({ card, field });
    }
  }
  for (const item of requirements) {
    reference('id', item.activeStageRunId, item.id, 'activeStageRunId');
    reference('sessionId', item.sessionId, item.id, 'sessionId');
    reference('turnId', item.turnId, item.id, 'turnId');
  }
  for (const [card, page] of pages) {
    const runs = Array.isArray(page.runs) ? page.runs : [];
    for (const [i, run] of runs.entries()) {
      const field = `runs[${i}]`;
      reference('id', run?.parentRunId, card, field + '.parentRunId');
      reference('turnId', run?.boundaryTurnId, card, field + '.boundaryTurnId');
      reference('nativeThreadId', run?.unconfirmed?.nativeThreadId, card, field + '.unconfirmed.nativeThreadId');
      if (Array.isArray(run?.controlReceipts)) {
        for (const [j, receipt] of run.controlReceipts.entries()) {
          reference('id', receipt?.resultRunId, card, `${field}.controlReceipts[${j}].resultRunId`);
        }
      }
      if (Array.isArray(run?.subagents)) {
        for (const [j, child] of run.subagents.entries()) {
          reference('nativeThreadId', child?.parentThreadId, card, `${field}.subagents[${j}].parentThreadId`);
        }
      }
    }
    const older = Array.isArray(page.older) ? page.older : [];
    for (const [i, part] of [page, ...older].entries()) {
      if (!Array.isArray(part?.events)) continue;
      const prefix = i === 0 ? 'events' : `older[${i - 1}].events`;
      for (const [j, e] of part.events.entries()) {
        reference('id', e?.stageRunId, card, `${prefix}[${j}].stageRunId`);
        reference('turnId', e?.turnId, card, `${prefix}[${j}].turnId`);
      }
    }
  }
  return issues;
}

function checkStageOwner(run, start, end, entries, field, check) {
  // Mirrors stageSessionID / BranchSessionID. A blocked pre-launch attempt
  // can have no identity at all; never invent one from the current account.
  const { requested, resolved, observed, sessionId, nativeThreadId, turnId } = run;
  const inherited = start?.kind === 'stage.resume' || start?.kind === 'loop.continue';
  const started = !!(turnId || observed || nativeThreadId) || ['completed', 'paused', 'failed', 'cancelled'].includes(run.status);
  if (sessionId || resolved || started) {
    const fresh = 'session-' + createHash('sha256').update('requirement-stage:' + run.id).digest('hex');
    check(present(sessionId) && (inherited || sessionId === fresh),
      'stage_session_origin_invalid', field + '.sessionId');
    const matches = (identity) => present(identity?.evidenceSource) && identity.provider === 'codex'
      && identity.accountRef === requested?.accountRef;
    // A continuation is persisted with the parent's session before dispatch.
    // A launch refusal can therefore lack resolved/observed and a new turn.
    const pending = inherited && !started && !resolved && ['queued', 'blocked'].includes(run.status);
    check(requested?.provider === 'codex' && present(requested.accountRef) && (pending || matches(resolved))
      && (!started || (present(turnId) && present(nativeThreadId) && matches(observed))),
    'stage_account_binding_unverified', field);
  }
  check(entries.every((e) => {
    if (e.turnId !== undefined && (!present(e.turnId) || e.turnId !== turnId)) return false;
    return !executionEvent(e.kind) || (present(e.turnId) && start?.sequence < e.sequence
      && (!end || e.sequence < end.sequence || e === end));
  }), 'stage_event_turn_mismatch', field + '.turnId');
  if (run.subagents !== undefined) {
    check(Array.isArray(run.subagents) && run.subagents.every((child) => present(nativeThreadId)
      && child?.parentThreadId === nativeThreadId && present(child.threadId) && child.threadId !== nativeThreadId),
    'stage_subagent_owner_invalid', field + '.subagents');
  }
}

module.exports = { stageOwnership, checkStageOwner, executionEvent };

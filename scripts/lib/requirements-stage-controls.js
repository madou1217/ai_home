'use strict';

const { createHash } = require('node:crypto');

const present = (s) => typeof s === 'string' && s.trim() !== '';
const positive = (n) => Number.isSafeInteger(n) && n > 0;
const objectId = (s) => typeof s === 'string' && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(s);

// Match Go's StageControlInput field order, omitempty and JSON escaping.
function controlDigest(input) {
  const body = JSON.stringify(input).replace(/[<>&\u2028\u2029]/g, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'));
  return createHash('sha256').update(body).digest('hex');
}

function recoveryReceipt(run, change) {
  if (!Array.isArray(run.controlReceipts) || !present(change?.requestId) || !present(change.message)
    || Buffer.byteLength(change.requestId) > 160 || Array.from(change.message).length > 8000
    || change.type !== 'rework' || change.author !== 'user' || change.targetStepIndex !== 0
    || change.fromRevision !== run.revision || change.toRevision !== run.revision + 1
    || !Array.isArray(change.previousSteps) || !change.previousSteps.length
    || !positive(change.createdAt) || change.createdAt < run.recovery.at || change.createdAt > run.updatedAt) return false;
  const receipts = run.controlReceipts.filter((r) => r?.action === 'replan');
  const [receipt] = receipts;
  if (receipts.length !== 1 || receipt.resultRunId !== run.id || receipt.requestId !== change.requestId.trim()
    || run.controlReceipts.some((r) => r !== receipt && r?.requestId === receipt.requestId)) return false;
  return receipt.digest === controlDigest({
    recovery: { expectedEventId: run.unconfirmed.eventId, expectedTreeSha: run.recovery.treeSha,
      expectedProjectionDigest: run.recovery.projection?.digest, effectsReviewed: true },
    targetStepIndex: 0, expectedRevision: run.revision, instruction: change.message, requestId: change.requestId,
  });
}

// holdUnknownStage closes the projection, NOT the native work. Only
// replanHeldStage can subsequently account for this Do as failed. The
// service emits a replan on the old revision, not a second terminal event.
function reconciledFailure(run, entries, hold, change) {
  const { unconfirmed: proof, recovery, cursor = 0 } = run;
  const last = entries.at(-1);
  if (run.stage !== 'do' || run.status !== 'failed' || run.candidateSha || run.verdict || run.controlIntent
    || !present(run.observed?.serviceTier)
    || run.deferredLoopId || run.subagents?.length || !objectId(run.inputBoundaryParent)
    || hold?.kind !== 'stage.outcome_unknown' || hold !== entries.at(-2) || last?.kind !== 'stage.replan'
    || entries.some((e) => e !== last && e.kind === 'stage.replan')
    || last.actor !== 'runtime' || last.turnId !== run.turnId || last.at !== run.updatedAt) return false;
  if (proof?.kind !== 'turn.failed' || !present(proof.eventId) || !present(proof.runId)
    || proof.nativeThreadId !== run.nativeThreadId || !positive(proof.at) || proof.at !== run.lastActivityAt
    || !positive(proof.seq) || !Number.isSafeInteger(cursor) || cursor < 0 || cursor >= proof.seq
    || !present(hold.message) || !hold.message.endsWith(`（turn.failed #${proof.seq}）`)) return false;
  if (!present(recovery?.nativeTurnId) || recovery.effectsReviewed !== true || !objectId(recovery.treeSha)
    || !positive(recovery.at) || recovery.at < proof.at || recovery.at > last.at) return false;
  // A projection timeout is not a failed native command. The request digest
  // binds the native suffix to this exact old event and workspace tree.
  const p = recovery.projection;
  if (p === undefined) {
    if (!positive(recovery.failedCommands) || recovery.failedCommands > proof.seq) return false;
  } else if (!p || recovery.failedCommands !== 0 || !positive(p.nativeCalls) || p.nativeCalls > 32768
    || !positive(p.nativeCommands) || !positive(p.missingCommands) || p.nativeCalls < p.nativeCommands
    || p.nativeCommands <= p.missingCommands || p.nativeCommands - p.missingCommands > cursor
    || !positive(p.completedAt) || p.completedAt <= proof.at || p.completedAt > recovery.at
    || typeof p.digest !== 'string' || !/^[0-9a-f]{64}$/.test(p.digest)) return false;
  return recoveryReceipt(run, change);
}

// SnapshotForRecovery may reuse a previous commit from the same session.
// Check the direct ref and its contents, not a mutable label or current HEAD.
function verifyRecoveryBoundary(run, git) {
  const { boundarySha: sha, boundaryParent: parent, sessionId, recovery } = run;
  if (!objectId(sha) || !objectId(parent) || !objectId(recovery?.treeSha)
    || !present(sessionId) || !/^session-[a-f0-9]{64}$/.test(sessionId)) return false;
  const prefix = `refs/aih/checkpoints/${sessionId}/`;
  const rows = git(['for-each-ref', '--format=%(refname) %(objecttype) %(objectname) %(symref)', prefix]);
  const direct = rows.split('\n').some((row) => {
    const [name, type, id, target] = row.split(' ');
    return name.startsWith(prefix) && /^\d+$/.test(name.slice(prefix.length)) && type === 'commit' && id === sha && !target;
  });
  if (!direct) return false;
  // Like DescribeReview, do not let shallow history hide a parent (%P).
  const [header] = git(['cat-file', 'commit', sha]).split('\n\n', 1);
  const headers = header.split('\n');
  return headers[0] === `tree ${recovery.treeSha}` && headers[1] === `parent ${parent}`
    && !headers.slice(2).some((line) => /^(tree|parent) /.test(line))
    && git(['cat-file', '-t', recovery.treeSha]) === 'tree' && git(['cat-file', '-t', parent]) === 'commit';
}

module.exports = { controlDigest, reconciledFailure, verifyRecoveryBoundary };

'use strict';

const { createHash } = require('node:crypto');
const { isDeepStrictEqual } = require('node:util');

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
      expectedProjectionDigest: run.recovery.discardedPlan?.digest ?? run.recovery.interactive?.digest ?? run.recovery.mixedExit?.digest ?? run.recovery.projection?.digest, effectsReviewed: true },
    targetStepIndex: 0, expectedRevision: run.revision, instruction: change.message, requestId: change.requestId,
  });
}

// Discard is not adoption. A fresh read-only Plan contributes no step,
// candidate, or checkpoint exit. Sandbox denials are not process receipts.
function discardedPlan(run, change) {
  const p = run.recovery.discardedPlan;
  const bounded = (n) => Number.isSafeInteger(n) && n >= 0 && n <= 32768;
  return p && run.recovery.projection === undefined && run.generation === 1 && run.attempt === 1
    && !run.outputSummary && !run.boundarySha && !run.boundaryParent && !run.boundaryTurnId
    && objectId(run.inputBoundarySha) && run.cursor > 0 && run.controlReceipts?.length === 1
    && Array.isArray(change?.previousSteps) && change.previousSteps.every((step) => step?.status === 'pending'
      && !step.startedAt && !step.completedAt && !step.outputSummary)
    && bounded(p.webSearches) && bounded(p.discoveries) && bounded(p.nonzeroExits) && p.nonzeroExits <= p.nativeCommands
    && bounded(p.sandboxDenials) && p.sandboxDenials <= 1 && p.nativeCalls >= p.nativeCommands + p.sandboxDenials;
}

// Before the first local acceptance, a rejected candidate is not a local
// parent. Reconstruct the same uninterrupted chain as reworkPlanInput. Later
// workflow changes must not be used to attest to these original dispatches.
function reworkPlanInput(run, item, prior) {
  if (item.parallel || !run.recovery?.discardedPlan || run.stage !== 'plan' || !Array.isArray(item.interventions)
    || !positive(run.revision) || run.revision < 2 || prior.length !== 3 * (run.revision - 1)) return false;
  const seen = new Set();
  const specs = new Map([['plan', run.requested]]);
  let parent;
  let input = prior[0]?.inputBoundarySha;
  if (!objectId(input)) return false;
  for (const [i, r] of prior.entries()) {
    const revision = Math.floor(i / 3) + 1;
    if (!r || r.stage !== ['plan', 'do', 'review'][i % 3] || r.status !== 'completed' || r.revision !== revision
      || r.parentRunId !== parent || r.inputBoundarySha !== input || r.inputBoundaryParent !== undefined
      || r.boundaryParent !== undefined || r.attempt !== 1 || r.generation !== 1 || r.controlIntent || r.recovery
      || r.deferredLoopId || r.subagents?.length || r.unconfirmed || !r.requested
      || (specs.has(r.stage) && !isDeepStrictEqual(specs.get(r.stage), r.requested))
      || r.sessionId !== 'session-' + createHash('sha256').update('requirement-stage:' + r.id).digest('hex')) return false;
    specs.set(r.stage, r.requested);
    for (const id of [r.id, r.sessionId, r.turnId, r.nativeThreadId]) {
      if (!present(id) || seen.has(id)) return false;
      seen.add(id);
    }
    parent = r.id;
    if (r.stage === 'review') {
      const change = item.interventions[revision - 1];
      const receipt = r.controlReceipts?.[0];
      if (r.boundarySha !== input || r.candidateSha !== input || r.boundaryTurnId || r.verdict !== 'changes_requested'
        || change?.type !== 'rework' || change.author !== 'user' || change.targetStepIndex !== 0 || change.worktree
        || change.fromRevision !== revision || change.toRevision !== revision + 1 || !present(change.requestId)
        || !present(change.message) || !positive(change.createdAt) || change.createdAt < r.createdAt || change.createdAt > r.updatedAt
        || r.controlReceipts?.length !== 1 || receipt?.action !== 'replan' || receipt.requestId !== change.requestId.trim()
        || receipt.resultRunId !== r.id || ![0, undefined].some((targetStepIndex) => receipt.digest === controlDigest({
          targetStepIndex, expectedRevision: revision, instruction: change.message, requestId: change.requestId }))) return false;
    } else {
      if (r.controlReceipts?.length || r.candidateSha || r.verdict) return false;
      if (r.stage === 'plan' && (r.boundarySha || r.boundaryTurnId)) return false;
      if (r.stage === 'do') {
        if (!objectId(r.boundarySha) || r.boundaryTurnId !== r.turnId) return false;
        input = r.boundarySha;
      }
    }
  }
  return run.parentRunId === parent && run.inputBoundarySha === input
    && [run.id, run.sessionId, run.turnId, run.nativeThreadId].every((id) => present(id) && !seen.has(id));
}

function publishedRecoveryInput(run, { item, prior, sources }) {
  const { published, reviewed } = sources;
  if (reviewed.get(item.workspacePath)?.some((other) => other.id !== item.id
    && (!positive(other.submittedAt) || other.submittedAt <= run.recovery?.at))) return false;
  if (item.workspaceKind !== 'local' || item.requirePublishedDependencies !== true
    || !Array.isArray(item.dependsOn) || !item.dependsOn.length || new Set(item.dependsOn).size !== item.dependsOn.length
    || run.generation !== 1 || run.attempt !== 1 || !objectId(run.inputBoundarySha)
    || run.inputBoundaryParent !== undefined || run.boundaryParent !== undefined || !positive(run.createdAt)
    || !item.dependsOn.every((id) => id !== item.id && published.get(id)?.publication.publishedAt <= (prior[0] || run).createdAt)) return false;
  if (run.revision !== 1) return reworkPlanInput(run, item, prior);
  if (run.stage === 'plan') return !prior.length && !run.parentRunId && !!run.recovery?.discardedPlan;
  const [plan] = prior;
  return run.stage === 'do' && !!(run.recovery?.projection || run.recovery?.interactive)
    && prior.length === 1 && plan?.stage === 'plan' && plan.status === 'completed' && plan.revision === 1
    && plan.attempt === 1 && plan.generation === 1 && !plan.parentRunId && !plan.controlIntent && !plan.recovery
    && plan.id === run.parentRunId && plan.inputBoundarySha === run.inputBoundarySha
    && plan.inputBoundaryParent === undefined && !plan.boundarySha && !plan.boundaryParent
    && ['sessionId', 'turnId', 'nativeThreadId'].every((key) => present(plan[key]) && plan[key] !== run[key]);
}

// holdUnknownStage closes the projection, NOT the native work. Only
// replanHeldStage can subsequently account for this run as failed. The
// service emits a replan on the old revision, not a second terminal event.
function reconciledFailure(run, entries, hold, change, firstInput) {
  const { unconfirmed: proof, recovery, cursor = 0 } = run;
  const last = entries.at(-1);
  if (!['plan', 'do'].includes(run.stage) || run.status !== 'failed' || run.candidateSha || run.verdict || run.controlIntent
    || !present(run.observed?.serviceTier)
    || run.deferredLoopId || run.subagents?.length || (!objectId(run.inputBoundaryParent) && !(firstInput?.planIdentity && publishedRecoveryInput(run, firstInput)))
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
  const plan = run.stage === 'plan';
  if (plan ? !discardedPlan(run, change) : recovery.discardedPlan !== undefined) return false;
  const a = recovery.interactive;
  if (a !== undefined && (!a || plan || recovery.projection !== undefined || run.generation !== 1 || run.attempt !== 1
    || a.failedHooks !== 1 || !positive(a.terminalWrites) || a.terminalWrites > a.nativeCalls - a.nativeCommands
    || !Number.isSafeInteger(a.nonzeroExits) || a.nonzeroExits < 0 || a.nonzeroExits >= a.nativeCommands)) return false;
  const mixed = recovery.mixedExit;
  if (mixed !== undefined && (!mixed || plan || recovery.projection !== undefined || a !== undefined
    || run.attempt < 2 || run.attempt !== run.generation || !present(run.parentRunId) || !objectId(run.inputBoundaryParent)
    || !positive(mixed.nonzeroExits) || mixed.nonzeroExits >= mixed.nativeCommands)) return false;
  const p = plan ? recovery.discardedPlan : a ?? mixed ?? recovery.projection;
  const draft = plan && p?.draftSha256 !== undefined;
  if (draft) {
    if (typeof p.draftSha256 !== 'string' || !/^[0-9a-f]{64}$/.test(p.draftSha256)
      || p.missingCommands !== 0 || p.nativeCalls !== p.nativeCommands || p.webSearches !== 0
      || p.nonzeroExits !== 0 || p.sandboxDenials !== 0 || !positive(run.createdAt)
      || p.completedAt < run.createdAt || p.completedAt >= proof.at) return false;
  } else if (p !== undefined && (!positive(p?.missingCommands) || p?.completedAt <= proof.at || p?.draftSha256 !== undefined)) return false;
  if (p === undefined) {
    if (!positive(recovery.failedCommands) || recovery.failedCommands > proof.seq) return false;
  } else if (!p || recovery.failedCommands !== 0 || !positive(p.nativeCalls) || p.nativeCalls > 32768
    || !positive(p.nativeCommands) || p.nativeCalls < p.nativeCommands
    || p.nativeCommands <= p.missingCommands || p.nativeCommands - p.missingCommands > cursor
    || !positive(p.completedAt) || p.completedAt > recovery.at
    || typeof p.digest !== 'string' || !/^[0-9a-f]{64}$/.test(p.digest)) return false;
  return recoveryReceipt(run, change);
}

// SnapshotForRecovery may reuse a previous commit from the same session.
// Check the direct ref and its contents, not a mutable label or current HEAD.
function directCheckpoint(git, sha, owners) {
  if (!objectId(sha)) return false;
  const rows = git(['for-each-ref', `--points-at=${sha}`, '--format=%(refname) %(objecttype) %(objectname) %(symref)', 'refs/aih/checkpoints/']);
  return rows.split('\n').some((row) => {
    const [name, type, id, target] = row.split(' ');
    const match = /^refs\/aih\/checkpoints\/([a-zA-Z0-9_-]{1,96})\/\d+$/.exec(name);
    return match && owners.includes(match[1]) && type === 'commit' && id === sha && !target;
  });
}

function checkpointHeader(git, sha) {
  // Read raw headers, since shallow history can hide a parent in %P.
  const [header] = git(['cat-file', 'commit', sha]).split('\n\n', 1);
  const [tree, parent, ...rest] = header.split('\n');
  if (!tree.startsWith('tree ') || !parent?.startsWith('parent ') || rest.some((line) => /^(tree|parent) /.test(line))
    || !objectId(tree.slice(5)) || !objectId(parent.slice(7))) return null;
  return { tree: tree.slice(5), parent: parent.slice(7) };
}

function verifyRecoveryBoundary(run, git, item, prior, index, verifySource) {
  const { sessionId, recovery } = run;
  const plan = run.stage === 'plan';
  if (plan ? !recovery?.discardedPlan || recovery.projection !== undefined || recovery.interactive !== undefined || recovery.mixedExit !== undefined
    || run.boundarySha || run.boundaryParent || run.boundaryTurnId
    : run.stage !== 'do' || recovery?.discardedPlan !== undefined || !run.turnId || run.boundaryTurnId !== run.turnId
      || run.inputBoundaryParent !== run.boundaryParent) return false;
  const sha = plan ? run.inputBoundarySha : run.boundarySha;
  let parent = run.inputBoundaryParent;
  if (!objectId(recovery?.treeSha) || !present(sessionId) || !/^session-[a-f0-9]{64}$/.test(sessionId)) return false;
  const rework = !parent && run.revision > 1;
  if (!parent) {
    const initial = (prior[0] || run).inputBoundarySha;
    if (!publishedRecoveryInput(run, { item, prior, sources: index }) || !directCheckpoint(git, initial, [item.id])) return false;
    const input = checkpointHeader(git, initial);
    const sources = item.dependsOn.map((id) => index.published.get(id));
    if (!input || !sources.every(verifySource) || !sources.some(({ publication: p }) =>
      p.sourceCommit === input.parent && p.sourceTree === input.tree)
      || git(['cat-file', 'commit', input.parent]).split('\n', 1)[0] !== `tree ${input.tree}`
      || git(['cat-file', '-t', input.tree]) !== 'tree') return false;
    parent = input.parent;
  }
  const owners = rework ? [prior.at(-2).sessionId] : plan ? [item.id, ...prior.filter((r) => r?.stage === 'do' && r.boundarySha === sha
    && r.boundaryParent === parent && r.turnId && r.boundaryTurnId === r.turnId).map((r) => r.sessionId)] : [sessionId];
  if (!objectId(parent) || !directCheckpoint(git, sha, owners)) return false;
  const header = checkpointHeader(git, sha);
  return header?.tree === recovery.treeSha && header.parent === parent
    && git(['cat-file', '-t', recovery.treeSha]) === 'tree' && git(['cat-file', '-t', parent]) === 'commit';
}

// Recheck the original immutable input, not the now-edited live checkout.
function verifyWorktreeInput(item, move, runs, sources, git, verifySource) {
  const { expectedInputSha: sha, expectedBaseSha: parent, baseRequirementId } = move.worktree;
  const base = sources.published.get(baseRequirementId);
  if (!base || base.workspacePath !== move.worktree.originalPath || base.commitSha !== parent
    || !verifySource(base) || !Array.isArray(item.dependsOn) || !item.dependsOn.every((id) =>
      sources.published.has(id) && verifySource(sources.published.get(id)))) return false;
  const owners = [item.id, ...runs.filter((r) => r?.revision < move.fromRevision && r.stage === 'do'
    && r.turnId && r.boundaryTurnId === r.turnId && r.boundarySha === sha && r.boundaryParent === parent)
    .map((r) => r.sessionId)];
  if (!directCheckpoint(git, sha, owners)) return false;
  const header = checkpointHeader(git, sha);
  return header?.parent === parent && header.tree === base.publication.sourceTree
    && git(['cat-file', '-t', header.tree]) === 'tree' && git(['cat-file', '-t', parent]) === 'commit'
    && git(['cat-file', 'commit', parent]).split('\n', 1)[0] === `tree ${header.tree}`;
}

module.exports = { controlDigest, reconciledFailure, verifyRecoveryBoundary, verifyWorktreeInput };

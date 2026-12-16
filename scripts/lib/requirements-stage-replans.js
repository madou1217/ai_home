'use strict';

const { isDeepStrictEqual } = require('node:util');
const { controlDigest } = require('./requirements-stage-controls');

const present = (s) => typeof s === 'string' && s.trim() !== '';
const positive = (n) => Number.isSafeInteger(n) && n > 0;

// An old pre-launch refusal may have no observation, but its actual
// StageAgentSpec still had to pass validateWorkflow at claim time.
function validSpec(a) {
  const bounded = (s, max) => typeof s === 'string' && Array.from(s).length <= max;
  return a?.provider === 'codex' && present(a.accountRef) && a.accountRef.startsWith('acct_')
    && present(a.name) && bounded(a.name, 100) && present(a.model) && present(a.reasoningEffort)
    && ['fast', 'default'].includes(a.serviceTier) && (a.description === undefined || bounded(a.description, 1000))
    && (a.developerInstructions === undefined || bounded(a.developerInstructions, 12000));
}

// Recreate StageAgentSpec in Go struct order, independent of export key order.
function spec({ name, description, developerInstructions, provider, accountRef, model, reasoningEffort, serviceTier }) {
  return { name, description: description || undefined, developerInstructions: developerInstructions || undefined,
    provider, accountRef, model, reasoningEffort, serviceTier };
}

function ordinaryReceipt(run, change, receipt, workflow, item, sources) {
  const { requestId = '', message, targetStepIndex } = change;
  if (typeof requestId !== 'string' || Buffer.byteLength(requestId) > 160
    || receipt.resultRunId !== run.id || receipt.requestId !== (requestId.trim() || 'replan_' + receipt.digest)
    || run.controlReceipts.some((r) => r !== receipt && r?.requestId === receipt.requestId)) return null;
  if (change.worktree !== undefined) {
    const { expectedUpdatedAt, originalPath, targetPath, baseRequirementId, expectedBaseSha, expectedInputSha } = change.worktree || {};
    const { published, reviewed } = sources;
    const base = published.get(baseRequirementId);
    const siblings = reviewed.get(originalPath) || [];
    const worktree = { expectedUpdatedAt, originalPath, targetPath, baseRequirementId, expectedBaseSha, expectedInputSha };
    if (run.stage !== 'plan' || run.status !== 'completed' || !present(run.outputSummary) || !present(requestId)
      || targetStepIndex !== 0 || !positive(expectedUpdatedAt) || expectedUpdatedAt >= run.updatedAt
      || !present(originalPath) || originalPath === targetPath || targetPath !== item.workspacePath
      || item.workspaceKind !== 'local' || item.parallel || !item.requirePublishedDependencies
      || !Array.isArray(item.dependsOn) || !item.dependsOn.length
      || !item.dependsOn.every((id) => published.get(id)?.publication.publishedAt <= change.createdAt)
      || base?.workspacePath !== originalPath || base.commitSha !== expectedBaseSha || base.publication.publishedAt > change.createdAt
      || siblings.some((s) => !positive(s.submittedAt) || (s.submittedAt <= change.createdAt
        && (s.submittedAt > base.submittedAt || (s.submittedAt === base.submittedAt && s.id > base.id))))
      || run.inputBoundarySha !== expectedInputSha || run.inputBoundaryParent !== expectedBaseSha
      || !change.previousSteps.every((step) => step.status === 'pending' && !step.startedAt && !step.completedAt && !step.outputSummary)
      || !isDeepStrictEqual(worktree, change.worktree)) return null;
    return receipt.digest === controlDigest({ targetStepIndex, expectedRevision: run.revision, instruction: message, requestId, worktree })
      ? 'inherit' : null;
  }
  // A nil target and an explicit zero both reset all steps, but hash differently.
  const matches = (config) => (targetStepIndex === 0 ? [0, undefined] : [targetStepIndex]).some((target) =>
    receipt.digest === controlDigest({ workflow: config, targetStepIndex: target, expectedRevision: run.revision,
      instruction: message, requestId: requestId || undefined }));
  if (matches(undefined)) return 'inherit';
  const { plan, do: work, review } = workflow;
  if (![plan, work, review].every(validSpec) || !matches({ plan: spec(plan), do: spec(work), review: spec(review) })) return null;
  return 'replace';
}

function validChange(change, run, steps) {
  if (!present(change?.id) || change.type !== 'rework' || change.author !== 'user'
    || !present(change.message) || Array.from(change.message).length > 8000
    || change.fromRevision !== run.revision || change.toRevision !== run.revision + 1
    || !positive(change.createdAt) || !positive(run.createdAt) || change.createdAt < run.createdAt
    || change.createdAt > run.updatedAt || !Array.isArray(steps) || !Array.isArray(change.previousSteps)
    || change.previousSteps.length !== steps.length || !Number.isSafeInteger(change.targetStepIndex)
    || change.targetStepIndex < 0 || change.targetStepIndex >= steps.length) return false;
  return change.previousSteps.every((s, i) => present(s?.id) && s.id === steps[i]?.id && s.index === i
    && present(s.text) && s.text === steps[i].text && (i >= change.targetStepIndex
      || (s.status === 'done' && positive(s.completedAt) && present(s.outputSummary))));
}

// A failed Plan can be replanned again before any Do receives its guidance.
// projectProgress records all such deliveries in the same turn.started event.
function auditDelivery(windows, changes, check) {
  let received = 0;
  for (const { run, turn, field } of windows) {
    if (run.stage !== 'do' || !turn) continue;
    const first = received;
    while (received < changes.length && changes[received].toRevision <= run.revision) {
      const c = changes[received];
      check(c.status === 'applied' && positive(c.appliedAt) && c.createdAt <= c.appliedAt
        && run.createdAt <= c.appliedAt && c.appliedAt <= turn.at, 'stage_replan_delivery_invalid', `interventions[${received}]`);
      received++;
    }
    const count = received - first;
    const delivery = typeof turn.message === 'string' && /\n本执行轮次已接收 (\d+) 条补充\/纠偏，落实情况见步骤产出$/.exec(turn.message);
    check((count ? delivery?.[1] === String(count) : !delivery) && turn.actor === 'runtime' && turn.turnId === run.turnId,
      'stage_replan_delivery_invalid', field + '.turnId');
  }
  for (let i = received; i < changes.length; i++) {
    const c = changes[i];
    check(false, c.status === 'pending' && !c.appliedAt ? 'stage_replan_pending' : 'stage_replan_delivery_invalid', `interventions[${i}]`);
  }
}

function auditReplans(item, windows, entries, changes, check, sources) {
  check(changes.filter((c) => c.worktree !== undefined).length <= 1, 'stage_worktree_invalid', 'interventions');
  check((!item.workspaceKind || item.workspaceKind === 'local') && ['plan', 'do', 'review'].every((k) => validSpec(item.workflow[k])),
    'stage_request_mismatch', 'workflow');
  check(windows[0].run.revision === 1 && changes.length === item.executionRevision - 1
    && new Set(changes.map((c) => c.id)).size === changes.length, 'stage_replan_chain_invalid', 'interventions');
  auditDelivery(windows, changes, check);
  // Walk backwards. Only a verified no-workflow request lets a later spec
  // attest to an earlier revision. A replacement severs all three links.
  let expected = { ...item.workflow };
  let revision = item.executionRevision;
  let recovery = false;
  for (let i = windows.length - 1; i >= 0; i--) {
    const { run, end, last, field } = windows[i];
    const events = (entries.get(run.id) || []).filter((e) => e.kind === 'stage.replan');
    const receipts = Array.isArray(run.controlReceipts) ? run.controlReceipts.filter((r) => r?.action === 'replan') : [];
    if (revision === run.revision) {
      check(!events.length && !receipts.length && !run.recovery, 'stage_replan_unexpected', field);
    } else {
      const change = changes[run.revision - 1];
      const linked = run.revision + 1 === revision && !run.controlIntent && !run.deferredLoopId
        && events.length === 1 && last === events[0] && last.actor === 'runtime' && last.turnId === run.turnId
        && last.at === run.updatedAt && end?.sequence < last.sequence && receipts.length === 1
        && validChange(change, run, item.steps);
      // reconciledFailure separately verifies the strict recovery-only digest.
      recovery = !!run.recovery;
      const mode = linked && (recovery ? !change.worktree && 'inherit' : ordinaryReceipt(run, change, receipts[0], expected, item, sources));
      check(mode, 'stage_replan_unverified', field + '.controlReceipts');
      if (mode !== 'inherit') expected = {};
      revision = run.revision;
    }
    const previous = expected[run.stage];
    check(validSpec(run.requested) && (previous ? isDeepStrictEqual(run.requested, previous) : revision !== item.executionRevision),
      recovery ? 'stage_recovery_config_mismatch' : 'stage_request_mismatch', field);
    expected[run.stage] = run.requested;
  }
}

module.exports = { auditReplans };

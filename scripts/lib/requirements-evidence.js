'use strict';

const path = require('node:path');
const { readTimeline, loopReceipt, auditStepEvents } = require('./requirements-timeline');
const { auditStages } = require('./requirements-stage-evidence');
const { stageOwnership } = require('./requirements-stage-ownership');
const { auditPublication, publicationIndex } = require('./requirements-publication');

const nonempty = (value) => typeof value === 'string' && value.trim().length > 0;
const positive = (value) => Number.isSafeInteger(value) && value > 0;
const gitObject = (value) => typeof value === 'string' && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(value);

function auditRequirement(item, eventPage, options, sources) {
  const issues = [];
  const requireEvidence = (condition, code, field) => {
    if (!condition) issues.push({ code, field });
  };
  const result = {
    requirementId: item.id,
    status: item.status,
    executionRevision: item.executionRevision,
    workflow: item.workflow ? 'staged' : 'legacy',
    issues,
    checkpointObject: 'not_checked',
    repeatedSubmission: 'not_observed',
  };
  requireEvidence(positive(item.executionRevision), 'execution_revision_missing', 'executionRevision');
  requireEvidence(['plan', 'goal', 'loop'].includes(item.mode), 'execution_mode_unknown', 'mode');
  for (const field of ['assignedProvider', 'assignedAccountRef', 'assignedModel', 'sessionId', 'turnId']) {
    requireEvidence(nonempty(item[field]), 'execution_identity_missing', field);
  }
  requireEvidence(nonempty(item.workspacePath)
    && (path.posix.isAbsolute(item.workspacePath) || path.win32.isAbsolute(item.workspacePath)),
  'workspace_path_invalid', 'workspacePath');
  if (!Array.isArray(item.steps) || item.steps.length === 0) {
    requireEvidence(false, 'execution_steps_missing', 'steps');
  } else {
    item.steps.forEach((step, index) => {
      requireEvidence(step && step.index === index && step.status === 'done'
        && nonempty(step.outputSummary) && positive(step.completedAt), 'step_evidence_incomplete', `steps[${index}]`);
    });
  }

  const candidate = item.reviewSnapshot;
  const hasCandidate = candidate && typeof candidate === 'object' && !Array.isArray(candidate);
  requireEvidence(hasCandidate, 'review_snapshot_missing', 'reviewSnapshot');
  if (hasCandidate) {
    requireEvidence(gitObject(candidate.commitSha) && gitObject(candidate.treeSha)
      && (candidate.baseSha === '' || gitObject(candidate.baseSha))
      && candidate.revision === item.executionRevision && positive(candidate.createdAt),
    'review_snapshot_invalid', 'reviewSnapshot');
    const listed = Array.isArray(candidate.files);
    requireEvidence(listed && Number.isSafeInteger(candidate.totalFiles)
      && candidate.totalFiles >= 0 && candidate.files.length === candidate.totalFiles && !candidate.filesTruncated,
    'review_file_manifest_incomplete', 'reviewSnapshot.files');
    if (listed) {
      const paths = new Set();
      candidate.files.forEach((file, index) => {
        const value = file && file.path;
        const safe = nonempty(value) && !value.includes('\0') && !path.posix.isAbsolute(value) && !path.win32.isAbsolute(value)
          && !/^[a-z]:/i.test(value) && !value.split(/[\\/]/).includes('..') && !paths.has(value);
        requireEvidence(safe, 'review_file_path_invalid', 'reviewSnapshot.files[' + index + ']');
        requireEvidence(['A', 'D', 'M', 'T'].includes(file?.status), 'review_file_status_invalid', `reviewSnapshot.files[${index}]`);
        paths.add(value);
      });
    }
  }
  requireEvidence(positive(item.reviewedAt) && item.reviewedRevision === item.executionRevision
    && nonempty(item.reviewSummary) && Array.from(item.reviewSummary.trim()).length >= 20
    && Array.from(item.reviewSummary.trim()).length <= 20000
    && gitObject(item.reviewedCommitSha) && hasCandidate && item.reviewedCommitSha === candidate.commitSha,
  'review_approval_incomplete', 'reviewedCommitSha');
  requireEvidence(['done', 'archived'].includes(item.status) && positive(item.submittedAt)
    && gitObject(item.commitSha) && item.commitSha === item.reviewedCommitSha,
  'submission_incomplete', 'commitSha');
  // Absent milestones are already gaps above, not evidence of a reversed clock.
  if (positive(candidate?.createdAt) && positive(item.reviewedAt)) {
    requireEvidence(candidate.createdAt <= item.reviewedAt, 'review_timestamp_order_invalid', 'reviewedAt');
  }
  if (positive(item.submittedAt)) {
    const prior = [candidate?.createdAt, item.reviewedAt].filter(positive);
    requireEvidence(prior.every((time) => time <= item.submittedAt), 'review_timestamp_order_invalid', 'submittedAt');
  }

  const events = readTimeline(item.id, eventPage, requireEvidence);
  result.eventCount = events.length;
  requireEvidence(!events.some((event) => event.revision > item.executionRevision), 'snapshot_outdated', 'events');
  const current = events.filter((e) => e.revision === item.executionRevision);
  // Events are newest first. A replaced candidate invalidates the previous
  // approval, even if the earlier events form a valid chain in isolation.
  const snapshot = current.find((e) => e.kind === 'review.snapshot');
  const approval = current.find((e) => e.kind === 'review.approved');
  const submissions = current.filter((e) => e.kind === 'submitted');
  const submitted = submissions[0];
  requireEvidence(snapshot?.actor === 'reviewer' && gitObject(candidate?.commitSha)
    && snapshot.message === `待审快照已固定：${candidate.commitSha}\n相对基线共 ${candidate.totalFiles} 个文件，请检查这一版本后给出 Review 结论`
    && snapshot.at >= candidate.createdAt && snapshot.at <= item.reviewedAt
    && approval?.actor === 'reviewer' && approval.at === item.reviewedAt
    && approval.message === item.reviewSummary + '\n验收快照：' + item.reviewedCommitSha
    && submitted?.actor === 'system' && submitted.at === item.submittedAt
    && submitted.message === '验收快照已保存：' + item.commitSha
    && snapshot.sequence < approval.sequence && approval.sequence < submitted.sequence,
  'review_event_chain_incomplete', 'events');
  requireEvidence(submissions.length <= 1, 'duplicate_submission_event', 'events');
  const changes = item.interventions === undefined ? [] : item.interventions;
  const validChanges = Array.isArray(changes) && changes.every((c) => c && typeof c === 'object' && !Array.isArray(c));
  requireEvidence(validChanges, 'intervention_unverified', 'interventions');
  // Staged delivery is bound to the first receiving Do, not to a Plan or a date alone.
  if (validChanges && !item.workflow) {
    requireEvidence(changes.every((c) => c.status === 'applied' && positive(c.appliedAt))
      && new Set(changes.map((c) => c.toRevision)).size === changes.length, 'intervention_unverified', 'interventions');
  }
  const loop = loopReceipt(item, current);
  requireEvidence(!loop || item.mode === 'loop', 'loop_mode_mismatch', 'mode');
  if (item.mode === 'loop') requireEvidence(loop?.sequence < snapshot?.sequence, 'loop_receipt_missing', 'events');
  const end = loop?.sequence ?? snapshot?.sequence;
  const steps = validChanges && (end || item.workflow) && Array.isArray(item.steps)
    ? auditStepEvents(item, events, end, requireEvidence) : [];
  if (item.workflow) {
    auditStages(item, eventPage?.runs, events, { snapshot, approval, loop, steps, sources, changes: validChanges ? changes : [] }, requireEvidence);
  } else requireEvidence(!eventPage?.runs?.length && !item.activeStageRunId && !events.some((e) => e.stageRunId || e.kind.startsWith('stage.')),
    'stage_workflow_missing', 'workflow');
  result.publication = auditPublication(item, current, submitted, options.requirePublication, requireEvidence);
  return result;
}

function auditSnapshot(snapshot, eventPages, options = {}) {
  if (!snapshot || !Array.isArray(snapshot.requirements) || !Array.isArray(eventPages)) {
    throw new Error('需要 requirements 快照和 pages 事件列表');
  }
  const seen = new Set();
  for (const item of snapshot.requirements) {
    if (!item || !nonempty(item.id) || seen.has(item.id)) throw new Error('需求 ID 缺失或重复');
    seen.add(item.id);
  }
  const pages = new Map();
  for (const entry of eventPages) {
    if (!entry || !nonempty(entry.requirementId) || pages.has(entry.requirementId)) {
      throw new Error('事件列表需要每条需求唯一的 requirementId');
    }
    pages.set(entry.requirementId, entry);
  }
  const collisions = stageOwnership(snapshot.requirements, pages);
  const ids = new Set(options.ids || []);
  for (const id of ids) if (!seen.has(id)) throw new Error('所选需求 ID 不在快照中: ' + id);
  const selected = snapshot.requirements.filter((item) =>
    (!ids.size || ids.has(item.id))
    && (!options.workspacePrefix || (typeof item.workspacePath === 'string'
      && item.workspacePath.startsWith(options.workspacePrefix))));
  if (!selected.length) throw new Error('筛选后没有需求，不能生成通过结论');
  const sources = publicationIndex(snapshot.requirements, pages);
  const results = selected.map((item) => {
    const result = auditRequirement(item, pages.get(item.id), options, sources);
    for (const field of collisions.get(item.id) || []) {
      result.issues.push({ code: 'stage_owner_conflict', field });
    }
    return result;
  });
  return { results, selected, pages, sources };
}

module.exports = { auditSnapshot };

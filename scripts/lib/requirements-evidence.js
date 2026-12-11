'use strict';

const path = require('node:path');

const nonempty = (value) => typeof value === 'string' && value.trim().length > 0;
const positive = (value) => Number.isSafeInteger(value) && value > 0;
const gitObject = (value) => typeof value === 'string' && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(value);

function auditRequirement(item, eventPage) {
  const issues = [];
  const requireEvidence = (condition, code, field) => {
    if (!condition) issues.push({ code, field });
  };
  const result = {
    requirementId: item.id,
    status: item.status,
    executionRevision: item.executionRevision,
    issues,
    checkpointObject: 'not_checked',
    repeatedSubmission: 'not_observed',
  };
  if (item.workflow) {
    requireEvidence(false, 'stage_workflow_requires_separate_audit', 'workflow');
    return result;
  }

  requireEvidence(positive(item.executionRevision), 'execution_revision_missing', 'executionRevision');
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
      requireEvidence(step && step.status === 'done' && nonempty(step.outputSummary) && positive(step.completedAt),
        'step_evidence_incomplete', 'steps[' + index + ']');
    });
  }

  const candidate = item.reviewSnapshot;
  const hasCandidate = candidate && typeof candidate === 'object' && !Array.isArray(candidate);
  requireEvidence(hasCandidate, 'review_snapshot_missing', 'reviewSnapshot');
  if (hasCandidate) {
    requireEvidence(gitObject(candidate.commitSha) && gitObject(candidate.treeSha)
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
        const safe = nonempty(value) && !path.posix.isAbsolute(value) && !path.win32.isAbsolute(value)
          && !/^[a-z]:/i.test(value) && !value.split(/[\\/]/).includes('..') && !paths.has(value);
        requireEvidence(safe, 'review_file_path_invalid', 'reviewSnapshot.files[' + index + ']');
        paths.add(value);
      });
    }
  }
  requireEvidence(positive(item.reviewedAt) && item.reviewedRevision === item.executionRevision
    && nonempty(item.reviewSummary) && item.reviewSummary.trim().length >= 20
    && gitObject(item.reviewedCommitSha) && hasCandidate && item.reviewedCommitSha === candidate.commitSha,
  'review_approval_incomplete', 'reviewedCommitSha');
  requireEvidence(['done', 'archived'].includes(item.status) && positive(item.submittedAt)
    && gitObject(item.commitSha) && item.commitSha === item.reviewedCommitSha,
  'submission_incomplete', 'commitSha');
  requireEvidence(hasCandidate && positive(candidate.createdAt) && positive(item.reviewedAt)
    && positive(item.submittedAt) && candidate.createdAt <= item.reviewedAt && item.reviewedAt <= item.submittedAt,
  'review_timestamp_order_invalid', 'submittedAt');

  if (!eventPage) {
    requireEvidence(false, 'events_missing', 'events');
    return result;
  }
  const info = eventPage.page;
  requireEvidence(info && info.view === 'raw' && info.scope === 'all' && info.stage === 'all'
    && !info.runId && info.direction === 'before' && info.order === 'desc' && info.hasMore === false && nonempty(info.afterCursor),
  'events_not_complete_raw_head', 'page');
  const events = eventPage.events;
  if (!Array.isArray(events)) {
    requireEvidence(false, 'events_invalid', 'events');
    return result;
  }
  const eventIds = new Set();
  let previous = Infinity;
  for (const [index, event] of events.entries()) {
    const valid = event && event.requirementId === item.id && nonempty(event.id)
      && nonempty(event.kind) && positive(event.at) && positive(event.sequence)
      && event.sequence < previous && !eventIds.has(event.id);
    requireEvidence(valid, 'event_identity_or_order_invalid', 'events[' + index + ']');
    if (event) {
      previous = event.sequence;
      eventIds.add(event.id);
    }
  }
  // Sequence is global, so gaps between this requirement's events are expected.
  // Retries and pauses also make a linear ranking of status names invalid.
  const current = events.filter((event) => event && positive(item.executionRevision)
    && event.revision === item.executionRevision);
  const snapshots = current.filter((event) => event.kind === 'review.snapshot'
    && hasCandidate && nonempty(event.message) && event.message.includes(candidate.commitSha));
  const approvals = current.filter((event) => event.kind === 'review.approved'
    && nonempty(event.message) && event.message.includes(item.reviewedCommitSha));
  const submissions = current.filter((event) => event.kind === 'submitted');
  requireEvidence(snapshots.length > 0 && approvals.length > 0 && submissions.length === 1
    && snapshots.some((snapshot) => approvals.some((approval) =>
      snapshot.sequence < approval.sequence && approval.sequence < submissions[0].sequence))
    && nonempty(submissions[0]?.message) && submissions[0].message.includes(item.commitSha),
  'review_event_chain_incomplete', 'events');
  if (submissions.length > 1) {
    requireEvidence(false, 'duplicate_submission_event', 'events');
  }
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
  const ids = new Set(options.ids || []);
  for (const id of ids) if (!seen.has(id)) throw new Error('所选需求 ID 不在快照中: ' + id);
  const selected = snapshot.requirements.filter((item) =>
    (!ids.size || ids.has(item.id))
    && (!options.workspacePrefix || (typeof item.workspacePath === 'string'
      && item.workspacePath.startsWith(options.workspacePrefix))));
  if (!selected.length) throw new Error('筛选后没有需求，不能生成通过结论');
  const results = selected.map((item) => auditRequirement(item, pages.get(item.id)));
  return { results, selected };
}

module.exports = { auditSnapshot };

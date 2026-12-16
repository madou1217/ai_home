'use strict';

const path = require('node:path');
const { readTimeline, loopReceipt, auditStepEvents } = require('./requirements-timeline');
const { historicalSummary } = require('./requirements-historical-tools');
const { auditStages } = require('./requirements-stage-evidence');
const { stageOwnership } = require('./requirements-stage-ownership');
const { auditReview } = require('./requirements-review');
const { auditPublication, auditDependencySources, publicationIndex } = require('./requirements-publication');

const nonempty = (value) => typeof value === 'string' && value.trim().length > 0;
const positive = (value) => Number.isSafeInteger(value) && value > 0;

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

  const events = readTimeline(item.id, eventPage, requireEvidence);
  result.eventCount = events.length;
  requireEvidence(!events.some((event) => event.revision > item.executionRevision), 'snapshot_outdated', 'events');
  const current = events.filter((e) => e.revision === item.executionRevision);
  const { snapshot, approval, submitted } = auditReview(item, current, requireEvidence);
  const dependencies = auditDependencySources(item, eventPage?.runs, events, sources, requireEvidence);
  if (dependencies) result.dependencySources = dependencies;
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
  const seen = new Map();
  for (const item of snapshot.requirements) {
    if (!item || !nonempty(item.id) || seen.has(item.id)) throw new Error('需求 ID 缺失或重复');
    seen.set(item.id, item);
  }
  const pages = new Map();
  const history = new Map();
  for (const entry of eventPages) {
    if (!entry || !nonempty(entry.requirementId) || pages.has(entry.requirementId)) {
      throw new Error('事件列表需要每条需求唯一的 requirementId');
    }
    pages.set(entry.requirementId, entry);
    if (entry.historicalTools !== undefined) {
      history.set(entry.requirementId, historicalSummary(seen.get(entry.requirementId), entry));
    }
  }
  const collisions = stageOwnership(snapshot.requirements, pages);
  const ids = new Set(options.ids || []);
  for (const id of ids) if (!seen.has(id)) throw new Error('所选需求 ID 不在快照中: ' + id);
  const selected = snapshot.requirements.filter((item) =>
    (!ids.size || ids.has(item.id))
    && (!options.workspacePrefix || (typeof item.workspacePath === 'string'
      && item.workspacePath.startsWith(options.workspacePrefix))));
  if (!selected.length) throw new Error('筛选后没有需求，不能生成通过结论');
  const sources = publicationIndex(snapshot.requirements, pages, collisions);
  const results = selected.map((item) => {
    const result = auditRequirement(item, pages.get(item.id), options, sources);
    if (history.has(item.id)) result.historicalTools = history.get(item.id);
    for (const field of collisions.get(item.id) || []) {
      result.issues.push({ code: 'stage_owner_conflict', field });
    }
    return result;
  });
  return { results, selected, pages, sources };
}

module.exports = { auditSnapshot };

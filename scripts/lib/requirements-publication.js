'use strict';

const { createHash } = require('node:crypto');
const { isDeepStrictEqual } = require('node:util');
const { checkStageOwner, executionEvent } = require('./requirements-stage-ownership');
const { auditReview } = require('./requirements-review');
const { readTimeline } = require('./requirements-timeline');

const digest = (value) => createHash('sha256').update(value).digest('hex');

// Derive names from the approved revision, never use arbitrary Git arguments
// supplied by the export. See application/requirements/publication.go.
function expectedPublication(item) {
  const { workspacePath, id, executionRevision: revision, commitSha: sha } = item;
  if (!/^[a-zA-Z0-9_-]{1,96}$/.test(id) || typeof workspacePath !== 'string'
    || !Number.isSafeInteger(revision) || revision < 1 || typeof sha !== 'string' || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(sha)) return null;
  const scope = digest(workspacePath);
  const operationId = digest([workspacePath, id, revision, sha].join('\0'));
  return {
    revision, operationId, candidateSha: sha, sourceCommit: sha, sourceTree: item.reviewSnapshot?.treeSha,
    sourceRef: `refs/heads/aih/requirements/${scope}/${id}-r${revision}-${sha.slice(0, 12)}`,
    receiptRef: `refs/aih/publications/${scope}/${operationId}`, publishedAt: item.publication?.publishedAt,
  };
}

function auditPublication(item, events, submitted, required, check) {
  const published = events.filter((e) => e.kind === 'source.published');
  if (!item.publication) {
    check(!required && !published.length, 'source_receipt_missing', 'publication');
    return 'not_recorded';
  }
  const plan = expectedPublication(item);
  const event = published[0];
  const valid = plan && isDeepStrictEqual(item.publication, plan) && Number.isSafeInteger(plan.publishedAt)
    && plan.publishedAt >= item.submittedAt && published.length === 1 && event.actor === 'user'
    && event.id === 'evt_pub_' + plan.operationId && event.at === plan.publishedAt
    && event.sequence > submitted?.sequence && event.message === `已创建源码版本分支 ${plan.sourceRef}，提交 ${plan.sourceCommit}`;
  check(valid, 'source_receipt_mismatch', 'publication');
  return valid ? 'recorded' : 'mismatch';
}

// A receipt proves a specific approved source, not the upstream card's full
// business history. Match the final Review to that source (stageApproval).
function approvedSource(item, runs, timeline, snapshot, approval) {
  if (!item.workflow) return !runs?.length && !item.activeStageRunId
    && !timeline.some((e) => e.stageRunId || e.kind.startsWith('stage.'));
  if (!Array.isArray(runs) || !runs.length) return false;
  const byRun = new Map();
  for (let i = timeline.length - 1; i >= 0; i--) {
    const e = timeline[i];
    if (e.stageRunId) {
      if (!byRun.has(e.stageRunId)) byRun.set(e.stageRunId, []);
      byRun.get(e.stageRunId).push(e);
    } else if (e.kind.startsWith('stage.') || executionEvent(e.kind)) return false;
  }
  // Require full run coverage, but do not recursively require exports of the
  // source's own dependencies to authenticate a direct receipt.
  const ids = [...byRun.keys()];
  if (ids.length !== runs.length || runs.some((run, i) => run?.id !== ids[i] || run.parentRunId !== ids[i - 1]
    || byRun.get(run.id).some((e) => e.stage !== run.stage || e.revision !== run.revision))) return false;
  const current = runs.filter((run) => run.revision === item.executionRevision);
  const plan = current.findLast((run) => run.stage === 'plan');
  const work = current.findLast((run) => run.stage === 'do');
  const run = runs.at(-1);
  if (plan?.status !== 'completed' || work?.status !== 'completed' || work.boundarySha !== item.commitSha
    || (work.boundaryParent && work.boundaryParent !== item.reviewSnapshot.baseSha)
    || !work.turnId || work.boundaryTurnId !== work.turnId || work.sessionId !== item.sessionId
    || work.turnId !== item.turnId || current.indexOf(plan) >= current.indexOf(work)) return false;
  const done = byRun.get(work.id).at(-1);
  if (done.kind !== 'stage.completed' || done.actor !== 'runtime' || done.turnId !== work.turnId
    || done.sequence >= snapshot.sequence) return false;
  if (run.id !== item.activeStageRunId || run.stage !== 'review' || run.revision !== item.executionRevision
    || item.activeStage !== 'review' || item.activeStageStatus !== 'completed' || run.status !== 'completed'
    || run.verdict !== 'approve' || (item.reviewVerdict && item.reviewVerdict !== run.verdict) || run.controlIntent
    || run.inputBoundarySha !== item.commitSha || run.candidateSha !== item.commitSha || run.boundarySha !== item.commitSha
    || run.inputBoundaryParent !== run.boundaryParent || run.inputBoundaryParent !== work.boundaryParent
    || !Number.isSafeInteger(run.createdAt)) return false;
  const entries = byRun.get(run.id);
  const starts = entries.filter((e) => ['stage.claimed', 'stage.resume', 'stage.retry-review'].includes(e.kind));
  const ends = entries.filter((e) => e.kind === 'stage.completed');
  const start = starts[0];
  const end = ends[0];
  if (starts.length !== 1 || ends.length !== 1 || start !== entries[0] || end !== entries.at(-1)) return false;
  let owned = true;
  checkStageOwner(run, start, end, entries, 'review', (ok) => { if (!ok) owned = false; });
  return owned && start.actor === 'runtime' && end.actor === 'runtime' && end.at === run.updatedAt && end.turnId === run.turnId
    && snapshot.sequence < start.sequence && start.sequence < end.sequence && end.sequence < approval.sequence
    && snapshot.at <= run.createdAt && run.createdAt <= start.at && start.at <= end.at && end.at <= approval.at;
}

// The whole export, not only --id, supplies source attestations. Do not
// infer a delivery from a branch, a candidate or the current checkout.
function publicationIndex(items, pages, collisions) {
  const published = new Map();
  const sequences = new Map();
  const reviewed = new Map();
  for (const item of items) {
    // A reviewed sibling need not itself be published. Only a later
    // submission can be ignored when reconstructing a historical hold.
    if (['done', 'archived'].includes(item.status) && item.commitSha && item.reviewedCommitSha === item.commitSha
      && item.reviewedAt && item.reviewedRevision === item.executionRevision) {
      if (!reviewed.has(item.workspacePath)) reviewed.set(item.workspacePath, []);
      reviewed.get(item.workspacePath).push(item);
    }
    if (!item.publication || collisions.has(item.id)) continue;
    let valid = true;
    const check = (ok) => { if (!ok) valid = false; };
    const page = pages.get(item.id);
    const timeline = readTimeline(item.id, page, check);
    if (!valid || timeline.some((e) => e.revision > item.executionRevision)) continue;
    const events = timeline.filter((e) => e.revision === item.executionRevision);
    const { snapshot, approval, submitted } = auditReview(item, events, check);
    if (!valid || !approvedSource(item, page.runs, timeline, snapshot, approval)
      || auditPublication(item, events, submitted, true, check) !== 'recorded') continue;
    published.set(item.id, item);
    sequences.set(item.id, events.find((e) => e.kind === 'source.published').sequence);
  }
  return { published, reviewed, sequences };
}

// Dependencies cannot be edited after dispatch. The one exception is an
// untouched Plan moved to a new checkout: saveReplan enables the gate then.
function sourceCutoff(item, runs, events, move) {
  if (move) {
    const changes = events.filter((e) => e.kind === 'stage.replan' && e.revision === move.fromRevision);
    const e = changes[0];
    const plan = Array.isArray(runs) && runs.find((r) => r?.id === e?.stageRunId);
    if (!item.workflow || changes.length !== 1 || e.actor !== 'runtime' || e.stage !== 'plan'
      || plan?.stage !== 'plan' || plan.revision !== move.fromRevision || plan.updatedAt !== e.at
      || !Number.isSafeInteger(move.createdAt) || move.createdAt > e.at) return null;
    return { at: move.createdAt, sequence: e.sequence };
  }
  const claim = events.findLast((e) => e.kind === (item.workflow ? 'stage.claimed' : 'queued'));
  if (!claim) return null;
  if (!item.workflow) return claim.actor === 'system' && !claim.stageRunId ? claim : null;
  const first = Array.isArray(runs) && runs[0];
  if (claim.actor !== 'runtime' || !first?.id || claim.stageRunId !== first.id || first.stage !== 'plan'
    || claim.stage !== first.stage || claim.revision !== first.revision || !Number.isSafeInteger(first.createdAt)
    || first.createdAt > claim.at) return null;
  return { at: first.createdAt, sequence: claim.sequence };
}

function auditDependencySources(item, runs, events, sources, check) {
  const required = item.requirePublishedDependencies;
  if (required === undefined || required === false) return;
  const gap = 'unavailable_or_mismatched';
  if (required !== true || !Array.isArray(item.dependsOn) || !item.dependsOn.length) {
    check(false, 'dependency_source_unverified', required !== true ? 'requirePublishedDependencies' : 'dependsOn');
    return gap;
  }
  if (item.status === 'ready' && !item.assignedAt && !item.activeStageRunId && !runs?.length
    && !events.some((e) => e.kind === 'queued' || e.kind === 'stage.claimed')) return;
  const move = Array.isArray(item.interventions) && item.interventions.find((change) => change?.worktree);
  const cutoff = sourceCutoff(item, runs, events, move);
  const prior = (id) => cutoff && id !== item.id && sources.sequences.get(id) < cutoff.sequence
    && sources.published.get(id)?.publication.publishedAt <= cutoff.at;
  const seen = new Set();
  let valid = true;
  for (const [i, id] of item.dependsOn.entries()) {
    if (seen.has(id) || !prior(id)) {
      check(false, 'dependency_source_unverified', `dependsOn[${i}]`);
      valid = false;
    }
    seen.add(id);
  }
  // A worktree's published base may not itself be a direct graph edge.
  if (move && !prior(move.worktree.baseRequirementId)) {
    check(false, 'dependency_source_unverified', 'interventions');
    valid = false;
  }
  return valid ? 'recorded' : gap;
}

function verifyPublication(item, git) {
  const plan = expectedPublication(item);
  const rows = git(['for-each-ref', '--format=%(refname) %(objecttype) %(objectname) %(symref)',
    plan.sourceRef, plan.receiptRef]).split('\n');
  const direct = (ref, type, sha) => rows.some((row) => row.trimEnd() === `${ref} ${type} ${sha}`);
  const tag = git(['show-ref', '--verify', '--hash', plan.receiptRef]);
  if ((git.receiptOid && tag !== git.receiptOid) || !direct(plan.sourceRef, 'commit', plan.sourceCommit) || !direct(plan.receiptRef, 'tag', tag)
    || Number(git(['cat-file', '-s', tag])) > 32768) return false;
  if (git.receiptOid) {
    // Preserve the Go receipt field order and JSON escaping. Include the final
    // newline in the object hash; git() trims it from display output.
    const { sourceRef, sourceCommit, sourceTree, candidateSha, revision, operationId, receiptRef, publishedAt } = plan;
    const body = JSON.stringify({ workspace: item.workspacePath, requirementId: item.id,
      sourceRef, sourceCommit, sourceTree, candidateSha, revision, operationId, receiptRef, publishedAt })
      .replace(/[<>&\u2028\u2029]/g, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'));
    const raw = `object ${sourceCommit}\ntype commit\ntag ${operationId}\ntagger AI Home <aih@localhost> ${Math.floor(publishedAt / 1000)} +0000\n\n${body}\n`;
    const oid = createHash(sourceCommit.length === 40 ? 'sha1' : 'sha256')
      .update(`tag ${Buffer.byteLength(raw)}\0${raw}`).digest('hex');
    if (oid !== tag) return false;
  }
  const data = git(['cat-file', 'tag', tag]);
  const split = data.indexOf('\n\n');
  const head = data.slice(0, split).split('\n');
  return split > 0 && head.length === 4 && head[0] === 'object ' + plan.sourceCommit && head[1] === 'type commit'
    && head[2] === 'tag ' + plan.operationId && head[3].startsWith('tagger ')
    && isDeepStrictEqual(JSON.parse(data.slice(split + 2)), { workspace: item.workspacePath, requirementId: item.id, ...plan });
}

module.exports = { auditPublication, auditDependencySources, publicationIndex, expectedPublication, verifyPublication };

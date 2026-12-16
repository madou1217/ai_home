'use strict';

const { createHash } = require('node:crypto');
const { isDeepStrictEqual } = require('node:util');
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

// The whole export, not only --id, supplies source attestations. Do not
// infer a delivery from a branch, a candidate or the current checkout.
function publicationIndex(items, pages) {
  const published = new Map();
  const reviewed = new Map();
  for (const item of items) {
    // A reviewed sibling need not itself be published. Only a later
    // submission can be ignored when reconstructing a historical hold.
    if (['done', 'archived'].includes(item.status) && item.commitSha && item.reviewedCommitSha === item.commitSha
      && item.reviewedAt && item.reviewedRevision === item.executionRevision) {
      if (!reviewed.has(item.workspacePath)) reviewed.set(item.workspacePath, []);
      reviewed.get(item.workspacePath).push(item);
    }
    if (!item.publication || !['done', 'archived'].includes(item.status)
      || !Number.isSafeInteger(item.submittedAt) || item.submittedAt <= 0
      || !Number.isSafeInteger(item.reviewedAt) || item.reviewedAt <= 0 || item.reviewedAt > item.submittedAt
      || !item.reviewSnapshot || item.reviewedRevision !== item.executionRevision || item.reviewSnapshot.revision !== item.executionRevision
      || item.reviewedCommitSha !== item.commitSha || item.reviewSnapshot.commitSha !== item.commitSha
      || typeof item.reviewSnapshot.treeSha !== 'string' || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(item.reviewSnapshot.treeSha)) continue;
    let valid = true;
    const check = (ok) => { if (!ok) valid = false; };
    const events = readTimeline(item.id, pages.get(item.id), check).filter((e) => e.revision === item.executionRevision);
    const submissions = events.filter((e) => e.kind === 'submitted');
    if (valid && submissions.length === 1 && submissions[0].at === item.submittedAt && submissions[0].actor === 'system'
      && submissions[0].message === '验收快照已保存：' + item.commitSha
      && auditPublication(item, events, submissions[0], true, check) === 'recorded') published.set(item.id, item);
  }
  return { published, reviewed };
}

function verifyPublication(item, git) {
  const plan = expectedPublication(item);
  const rows = git(['for-each-ref', '--format=%(refname) %(objecttype) %(objectname) %(symref)',
    plan.sourceRef, plan.receiptRef]).split('\n');
  const direct = (ref, type, sha) => rows.some((row) => row.trimEnd() === `${ref} ${type} ${sha}`);
  const tag = git(['show-ref', '--verify', '--hash', plan.receiptRef]);
  if (!direct(plan.sourceRef, 'commit', plan.sourceCommit) || !direct(plan.receiptRef, 'tag', tag)
    || Number(git(['cat-file', '-s', tag])) > 32768) return false;
  const data = git(['cat-file', 'tag', tag]);
  const split = data.indexOf('\n\n');
  const head = data.slice(0, split).split('\n');
  return split > 0 && head.length === 4 && head[0] === 'object ' + plan.sourceCommit && head[1] === 'type commit'
    && head[2] === 'tag ' + plan.operationId && head[3].startsWith('tagger ')
    && isDeepStrictEqual(JSON.parse(data.slice(split + 2)), { workspace: item.workspacePath, requirementId: item.id, ...plan });
}

module.exports = { auditPublication, publicationIndex, verifyPublication };

'use strict';

const { createHash } = require('node:crypto');
const { isDeepStrictEqual } = require('node:util');

const digest = (value) => createHash('sha256').update(value).digest('hex');

// Derive names from the approved revision, never use arbitrary Git arguments
// supplied by the export. See application/requirements/publication.go.
function expectedPublication(item) {
  const { workspacePath, id, executionRevision: revision, commitSha: sha } = item;
  if (!/^[a-zA-Z0-9_-]{1,96}$/.test(id) || typeof workspacePath !== 'string'
    || !Number.isSafeInteger(revision) || revision < 1 || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(sha)) return null;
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

module.exports = { auditPublication, verifyPublication };

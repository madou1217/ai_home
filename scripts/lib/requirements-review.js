'use strict';

const path = require('node:path');

const nonempty = (value) => typeof value === 'string' && value.trim().length > 0;
const positive = (value) => Number.isSafeInteger(value) && value > 0;
const gitObject = (value) => typeof value === 'string' && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(value);

// Use the same immutable candidate, approval and submission checks for the
// selected card and for a source receipt supplied by another card.
function auditReview(item, current, requireEvidence) {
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
  return { snapshot, approval, submitted };
}

module.exports = { auditReview };

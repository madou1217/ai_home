import type { Requirement } from './requirements-api';

export type ReviewReceipt = Pick<Requirement, 'status' | 'commitSha' | 'reviewedCommitSha' | 'reviewedAt' | 'reviewedRevision' | 'executionRevision'>;

export function hasReviewedSubmission(requirement?: ReviewReceipt): boolean {
  return Boolean(requirement && ['done', 'archived'].includes(requirement.status)
    && requirement.commitSha && requirement.reviewedCommitSha === requirement.commitSha
    && requirement.reviewedAt && requirement.reviewedRevision === (requirement.executionRevision || 1));
}

import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { Requirement, SourcePublication } from './requirements-api';
import { request, unconfirmed, version } from './requirement-request';
import { hasReviewedSubmission } from './requirement-review-status';

const writeOptions = { timeoutMs: 65000 }; // 45 s Git operation + 10 s persistence + transport

function endpoint(item: Requirement, action: string) {
  return `/${encodeURIComponent(item.id)}/${action}`;
}

function sameCard(item: Requirement, result?: Requirement): result is Requirement {
  return Boolean(result && result.id === item.id && result.executionRevision === item.executionRevision
    && result.workspaceKind === item.workspaceKind && result.workspacePath === item.workspacePath
    && result.activeStageRunId === item.activeStageRunId && result.sessionId === item.sessionId && result.turnId === item.turnId);
}

export async function prepareReviewSnapshot(item: Requirement, message: string, device: WebUiTransportTarget): Promise<Requirement> {
  const { requirement } = await request(device, 'POST', endpoint(item, 'review-snapshot'), {
    expectedRevision: item.executionRevision, expectedUpdatedAt: version(item), message
  }, writeOptions);
  if (!sameCard(item, requirement) || requirement.status !== 'review' || version(requirement) <= item.updatedAt
    || !requirement.reviewSnapshot?.commitSha || !requirement.reviewSnapshot.treeSha
    || requirement.reviewSnapshot.revision !== item.executionRevision || requirement.reviewSnapshot.message !== message) {
    throw new Error(unconfirmed);
  }
  return requirement;
}

export async function submitReview(item: Requirement, reviewSummary: string, device: WebUiTransportTarget): Promise<Requirement> {
  const snapshot = item.reviewSnapshot;
  if (!snapshot?.commitSha || !snapshot.treeSha || snapshot.revision !== item.executionRevision || item.status !== 'review') {
    throw new Error('请重新核对待审快照。');
  }
  const { requirement } = await request(device, 'POST', endpoint(item, 'submit'), {
    expectedRevision: snapshot.revision, expectedUpdatedAt: version(item), expectedSnapshotSha: snapshot.commitSha,
    message: snapshot.message, reviewSummary
  }, writeOptions);
  if (!sameCard(item, requirement) || requirement.status !== 'done' || !hasReviewedSubmission(requirement)
    || version(requirement) <= item.updatedAt || !(requirement.submittedAt > 0) || requirement.reviewSummary !== reviewSummary
    || requirement.commitSha !== snapshot.commitSha || requirement.commitMessage !== snapshot.message
    || requirement.reviewSnapshot?.commitSha !== snapshot.commitSha || requirement.reviewSnapshot.treeSha !== snapshot.treeSha
    || requirement.reviewSnapshot.revision !== snapshot.revision || requirement.reviewSnapshot.message !== snapshot.message) {
    throw new Error(unconfirmed);
  }
  return requirement;
}

export async function getPublication(item: Requirement, device: WebUiTransportTarget): Promise<{ publication: SourcePublication; existing: boolean }> {
  const { publication, existing } = await request(device, 'GET', endpoint(item, 'publication'), undefined, { timeoutMs: 40000 });
  if (!Number.isSafeInteger(publication?.publishedAt) || publication.publishedAt < 0 || existing !== (publication.publishedAt > 0)) {
    throw new Error('未取得有效的源码分支计划，请在原设备核对。');
  }
  return { publication, existing };
}

export function samePlan(plan: SourcePublication, receipt: SourcePublication): boolean {
  return plan.operationId === receipt.operationId && plan.receiptRef === receipt.receiptRef && plan.sourceRef === receipt.sourceRef
    && plan.revision === receipt.revision && plan.sourceCommit === receipt.sourceCommit && plan.sourceTree === receipt.sourceTree
    && plan.candidateSha === receipt.candidateSha && (plan.publishedAt === 0 || plan.publishedAt === receipt.publishedAt);
}

export async function publishSource(item: Requirement, plan: SourcePublication, device: WebUiTransportTarget): Promise<Requirement> {
  const { requirement } = await request(device, 'POST', endpoint(item, 'publication'), {
    expectedRevision: plan.revision, expectedSnapshotSha: plan.candidateSha, expectedOperationId: plan.operationId
  }, writeOptions);
  if (!sameCard(item, requirement) || !requirement.publication || !samePlan(plan, requirement.publication)
    || requirement.commitSha !== item.commitSha || requirement.reviewedAt !== item.reviewedAt
    || requirement.submittedAt !== item.submittedAt || requirement.reviewSummary !== item.reviewSummary) {
    throw new Error(unconfirmed);
  }
  return requirement;
}

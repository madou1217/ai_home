import { accountsAPI } from '@/services/api';
import type { AccountEgressBindingInput } from '@/types';

export interface BulkEgressTarget {
  provider: string;
  accountRef: string;
  label?: string;
}

/** 错误可能是代码，也可能是 { message, code }，不能对对象直接调用 trim。 */
export function egressErrorText(value: unknown): string {
  const text = (item: unknown) => typeof item === 'string' ? item.trim() : '';
  const detail = value as { message?: unknown; code?: unknown } | null;
  return text(value) || text(detail?.message) || text(detail?.code);
}

export function egressRequestError(error: unknown, fallback = '请求失败') {
  const data = (error as { response?: { data?: { error?: unknown; message?: unknown } } })?.response?.data;
  return egressErrorText(data?.message) || egressErrorText(data?.error) || egressErrorText(error) || fallback;
}

/**
 * 把同一个出口设置逐个应用到多个账号（同上游批量设置）。逐个串行：每次保存都会探测一次出口，
 * 并发会让同一个代理被同时探测 N 次。单个失败不影响其它账号，结果里列出失败项。
 */
export async function applyEgressToAccounts(targets: BulkEgressTarget[], input: AccountEgressBindingInput) {
  const failed: Array<BulkEgressTarget & { error: string }> = [];
  let applied = 0;
  let needsRefresh = false;
  for (const target of targets) {
    try {
      const response = await accountsAPI.saveAccountEgress(target.provider, target.accountRef, input);
      const { apply } = response;
      if (!response.ok || (apply && !apply.ok)) {
        const detail = egressErrorText(apply?.error) || egressErrorText(apply?.reason) || '出口设置未完成';
        const rollback = apply?.rolledBack ? '，已恢复原绑定'
          : apply?.rollbackError || apply?.rolledBack === false ? `，回滚失败：${egressErrorText(apply.rollbackError) || '请核对当前绑定'}`
            : apply ? '，请核对当前绑定' : '';
        if (apply && !apply.rolledBack) needsRefresh = true;
        failed.push({ ...target, error: detail + rollback });
      } else if (response.binding?.mode !== input.mode) {
        needsRefresh = true;
        failed.push({ ...target, error: '返回的绑定与所选策略不符，请重新核对' });
      } else {
        applied += 1;
      }
    } catch (error: unknown) {
      failed.push({ ...target, error: egressRequestError(error, '保存失败') });
    }
  }
  return { applied, failed, needsRefresh };
}

import type { ModelUsageStats } from '@/types';
import type { LedgerView } from './request-page-api';
import './RequestDetailsSection.css';

/** Keep the same workspace, time interval, provider and model when drilling down. */
export default function GatewayCoverage({ stats, open }: { stats: ModelUsageStats; open: (view: LedgerView) => void }) {
  const coverage = stats.gatewayCoverage;
  if (!coverage || !stats.totalCalls) return null;
  return (
    <div className="usage-coverage" role="group" aria-label="核对网关入账">
      <button type="button" onClick={() => open('usage')}>核对全部 {stats.totalCalls.toLocaleString()} 条入账</button>
      {coverage.callsWithoutSession > 0 && (
        <button type="button" onClick={() => open('without-session')}>
          {coverage.callsWithoutSession.toLocaleString()} 条无会话 ID（{coverage.tokensWithoutSession.toLocaleString()} Tokens）
        </button>
      )}
      {coverage.callsWithoutCost > 0 && (
        <button type="button" onClick={() => open('without-cost')}>
          {coverage.callsWithoutCost.toLocaleString()} 条无成本金额
        </button>
      )}
    </div>
  );
}

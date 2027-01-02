// 运行态恢复时间的纯格式化：账号徽章、运行时标签与移动端共用同一口径。
// 与 CLI 保持一致：明确区分「今日/明日/后日」与「凌晨/上午/中午/下午/晚间」，消除跨日与上下午歧义。

function chineseDayPeriod(hour: number): string {
  if (hour < 6) return '凌晨';
  if (hour < 11) return '上午';
  if (hour < 13) return '中午';
  if (hour < 18) return '下午';
  return '晚间';
}

export const formatChineseClockTime = (value?: number) => {
  const ts = Number(value || 0);
  if (!Number.isFinite(ts) || ts <= 0) return '';
  const target = new Date(ts);
  if (!Number.isFinite(target.getTime())) return '';
  const now = new Date();
  const pad = (n: number) => String(n).padStart(2, '0');
  const hhmm = `${pad(target.getHours())}:${pad(target.getMinutes())}`;
  const period = chineseDayPeriod(target.getHours());

  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const startOfTarget = new Date(target.getFullYear(), target.getMonth(), target.getDate()).getTime();
  const diffDays = Math.round((startOfTarget - startOfToday) / 86_400_000);

  if (diffDays === 0) return `今日${period} ${hhmm}`;
  if (diffDays === 1) return `明日${period} ${hhmm}`;
  if (diffDays === 2) return `后日${period} ${hhmm}`;
  return `${pad(target.getMonth() + 1)}-${pad(target.getDate())} ${period} ${hhmm}`;
};

export const formatRuntimeUntil = (value?: number) => {
  const ts = Number(value || 0);
  if (!ts) return '-';
  if (ts <= Date.now()) return '已恢复';
  return formatChineseClockTime(ts) || '-';
};

// 限流/额度类阻塞理应带恢复时间；上游没给时明确说「未提供」，
// 不把空白或原始错误留给用户猜。
const RESET_EXPECTED_STATUSES = new Set([
  'rate_limited',
  'quota_exhausted',
  'account_usage_exhausted',
  'account_no_resource_package',
  'cooling_down'
]);

export const formatRuntimeReset = (status?: string, until?: number) => {
  const ts = Number(until || 0);
  if (ts) return formatRuntimeUntil(ts);
  const key = String(status || '').trim();
  if (RESET_EXPECTED_STATUSES.has(key)) return '上游未提供，后台会自动重试';
  return '';
};

// 额度快照里的恢复时间按条目声明；取所有未来时间里最早的一个。
// snapshot 的 kind 联合很多，这里只做结构化读取，不让调用方依赖某个 shape。
export const getUsageSnapshotResetAt = (snapshot?: unknown) => {
  if (!snapshot || typeof snapshot !== 'object') return 0;
  const entries = (snapshot as { entries?: unknown }).entries;
  if (!Array.isArray(entries)) return 0;
  const now = Date.now();
  let earliest = 0;
  for (const entry of entries) {
    if (!entry || typeof entry !== 'object') continue;
    const ts = Number((entry as { resetAtMs?: unknown }).resetAtMs || 0);
    if (ts > now && (!earliest || ts < earliest)) earliest = ts;
  }
  return earliest;
};

// 账号恢复时间优先用实时运行态，其次用最近额度快照。
export const getAccountResetAt = (record: {
  runtimeUntil?: number | null;
  usageSnapshot?: unknown;
}) => {
  const runtimeUntil = Number(record.runtimeUntil || 0);
  if (runtimeUntil > Date.now()) return runtimeUntil;
  return getUsageSnapshotResetAt(record.usageSnapshot);
};

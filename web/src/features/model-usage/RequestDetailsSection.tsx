import { useEffect, useState } from 'react';
import { Drawer, Input, Select, Typography } from 'antd';
import { LeftOutlined, RightOutlined } from '@ant-design/icons';
import dayjs from 'dayjs';
import Button from '@/components/ui/AppButton';
import { useUrlTab } from '@/hooks/use-url-tab';
import type { Account, ModelUsageQuery } from '@/types';
import { accountName, outcomeLabel, sourceLabel, timingLabel, viewLabels } from './request-details-presentation';
import { readRequestPage, requestViews, type DetailFilter, type RequestPage, type RequestRow } from './request-page-api';
import './RequestDetailsSection.css';

export interface RequestDetailsProps {
  query: ModelUsageQuery;
  accounts: Map<string, Account>;
  revision: number;
  compact?: boolean;
}

const date = (ms: number) => dayjs(ms).format('MM-DD HH:mm:ss');
const tokens = (row: RequestRow) => row.hasUsage ? row.totalTokens.toLocaleString() : '—';
const cost = (row: RequestRow) => row.hasUsage && row.costUsd > 0 ? `$${row.costUsd}` : '—';

function Detail({ row, accounts, close }: { row: RequestRow; accounts: Map<string, Account>; close: () => void }) {
  const facts = [
    ['结果', outcomeLabel(row)], ['时间', dayjs(row.timestampMs).format('YYYY-MM-DD HH:mm:ss.SSS Z')],
    ['模型', row.model], ['Provider', row.provider], ['账号', accountName(accounts, row.accountRef)],
    ['账号引用', row.accountRef], ['请求 ID', row.requestId], ['会话 ID', row.sessionId],
    ['网关接口', row.endpoint], ['传输与耗时', timingLabel(row)], ['推理强度', row.reasoningEffort],
    ...(row.errorCode ? [['错误码', row.errorCode]] : []), ['用量来源', sourceLabel(row)],
    ...(row.hasUsage ? [
      ['普通输入', row.inputTokens.toLocaleString()], ['缓存读取', row.cacheReadInputTokens.toLocaleString()],
      ['缓存写入', row.cacheCreationInputTokens.toLocaleString()], ['普通输出', row.outputTokens.toLocaleString()],
      ['推理', row.reasoningOutputTokens.toLocaleString()], ['总 Tokens', tokens(row)], ['估算成本', cost(row)]
    ] : [])
  ];
  return (
    <Drawer open title="请求详情" onClose={close} width="min(480px, 100vw)">
      <dl className="request-facts">
        {facts.map(([label, value]) => <div key={label}>
          <dt>{label}</dt><dd>{value ? <Typography.Text copyable={['请求 ID', '会话 ID', '账号引用', '错误码'].includes(label)}>{value}</Typography.Text> : '未记录'}</dd>
        </div>)}
      </dl>
    </Drawer>
  );
}

export default function RequestDetailsSection(props: RequestDetailsProps) {
  const { query, accounts, revision, compact } = props;
  const [view, setView] = useUrlTab(requestViews, 'usage', 'view');
  const [kind, setKind] = useState<keyof DetailFilter>('requestId');
  const [draft, setDraft] = useState('');
  const [filters, setFilters] = useState<DetailFilter>({});
  const options = [...accounts.values()].filter(account => !query.provider || account.provider === query.provider)
    .map(account => ({ value: account.accountRef, label: `${account.provider} · ${accountName(accounts, account.accountRef)}` }));
  const key = JSON.stringify([query, revision, filters, view]);
  return (
    <section className={`request-journal${compact ? ' request-journal--compact' : ''}`} aria-label="网关请求明细">
      <div className="request-filters">
        <div className="request-views" role="group" aria-label="请求类型">
          {requestViews.map(item => <Button key={item} size="small" aria-pressed={item === view}
            type={item === view ? 'primary' : 'default'} onClick={() => setView(item)}>{viewLabels[item]}</Button>)}
        </div>
        <Select aria-label="筛选账号" allowClear showSearch optionFilterProp="label" placeholder="全部账号"
          value={filters.accountRef} options={options} className="request-account"
          onChange={accountRef => setFilters(prev => ({ ...prev, accountRef }))} />
        <div className="request-search">
          <Select aria-label="精确查询字段" value={kind} options={[
            { value: 'requestId', label: '请求 ID' }, { value: 'sessionId', label: '会话 ID' }
          ]} onChange={value => { setKind(value); setDraft(''); setFilters({ accountRef: filters.accountRef }); }} />
          <Input.Search aria-label="精确查询" placeholder="输入完整 ID" allowClear maxLength={kind === 'requestId' ? 128 : 256}
            value={draft} onChange={e => setDraft(e.target.value)}
            onSearch={text => setFilters({ accountRef: filters.accountRef, [kind]: text.trim() || undefined })} />
        </div>
        {Object.values(filters).some(Boolean) && <Button type="link" onClick={() => { setFilters({}); setDraft(''); }}>清除筛选</Button>}
      </div>
      <div className="request-caption">
        {view === 'usage' ? '按网关入账时间排列，不含本地扫描。仅有用量表示未记录交付结果。' : '按请求结束时间排列，仅含启用记录后的网关请求。流式请求即使返回 200 也可能失败。'}
        <span>{dayjs(query.from).format('MM-DD HH:mm')} 至 {dayjs(query.to).format('MM-DD HH:mm Z')}</span>
      </div>
      <Results key={key} {...props} view={view} filters={filters} />
    </section>
  );
}

function Results({ query, accounts, filters, view }: RequestDetailsProps & { filters: DetailFilter; view: RequestPage['view'] }) {
  const [cursors, setCursors] = useState(['']);
  const [page, setPage] = useState<RequestPage>();
  const [error, setError] = useState('');
  const [attempt, retry] = useState(0);
  const [row, open] = useState<RequestRow>();
  const cursor = cursors[cursors.length - 1];
  useEffect(() => {
    const controller = new AbortController();
    setError('');
    setPage(undefined);
    readRequestPage(query, view, filters, cursor, controller.signal).then(data => {
      if (!controller.signal.aborted) setPage(data);
    }).catch(reason => {
      if (!controller.signal.aborted) setError(reason?.response?.data?.message || reason?.message || '请求明细读取失败');
    });
    return () => controller.abort();
  }, [query, view, filters, cursor, attempt]);
  if (error) return <div role="status">{error} <Button onClick={() => retry(attempt + 1)}>重试</Button></div>;
  if (!page) return <div role="status">正在读取明细…</div>;
  return <>
    {page.droppedSinceStart > 0 && <div role="status">本次启动后有 {page.droppedSinceStart} 条请求结果未写入，入账数据独立保存。</div>}
    <div className="request-list">
      <div className="request-line request-heading" aria-hidden>
        <span>时间</span><span>模型 / 账号</span><span>接口 / 耗时</span><span>结果</span><span>Tokens / 估算</span>
      </div>
      {!page.rows.length && <p role="status">{view === 'usage' ? '该范围内没有网关入账记录。' : '该范围内没有匹配的请求结果。历史用量请看「网关入账」。'}</p>}
      {page.rows.map(item => (
        <button type="button" className="request-line" key={item.rowKey} onClick={() => open(item)}>
          <span>{date(item.timestampMs)}<small>{item.requestId || '未记录 ID'}</small></span>
          <span title={item.model}>{item.model || '未记录模型'}<small>{[item.provider, accountName(accounts, item.accountRef)].filter(Boolean).join(' · ')}</small></span>
          <span title={item.endpoint}>{item.endpoint || sourceLabel(item)}<small>{timingLabel(item)}</small></span>
          <span data-outcome={item.outcome}>{outcomeLabel(item)}<small>{item.errorCode || sourceLabel(item)}</small></span>
          <span>{tokens(item)}<small>{cost(item)}</small></span>
        </button>
      ))}
    </div>
    <div className="request-pager">
      <Button icon={<LeftOutlined />} disabled={cursors.length < 2} onClick={() => setCursors(cursors.slice(0, -1))}>上一页</Button>
      <span>第 {cursors.length} 页 · 本页 {page.rows.length} 条</span>
      <Button icon={<RightOutlined />} disabled={!page.nextCursor} onClick={() => setCursors([...cursors, page.nextCursor])}>下一页</Button>
    </div>
    {row && <Detail row={row} accounts={accounts} close={() => open(undefined)} />}
  </>;
}

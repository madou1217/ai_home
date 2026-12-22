import { useEffect, useMemo, useState } from 'react';
import { Empty, Input, Radio, Segmented, Select, Table, Tag, Tooltip, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { CheckCircleOutlined, CloseCircleOutlined, LoadingOutlined, SearchOutlined, ThunderboltOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import {
  countriesOf,
  countryFlag,
  describeScopeSummary,
  describeVerdict,
  groupLabel,
  isUsable,
  poolScopeProblem,
  resolvePoolScope,
  summarizeScope
} from './egress-upstream-presentation';
import type { EgressCatalogGroup, EgressPoolScope, EgressPoolStrategy, EgressUpstream, EgressUpstreamNode } from './types';
import './EgressUpstream.css';

export interface PoolSelection {
  scope: EgressPoolScope;
  strategy: EgressPoolStrategy;
}

interface PoolScopePickerProps {
  upstream: EgressUpstream | null;
  groups: EgressCatalogGroup[];
  poolReady: boolean;
  value: PoolSelection;
  onChange: (next: PoolSelection) => void;
  probing: boolean;
  onProbe: (nodeIds: string[]) => void;
}

const STRATEGY_HINTS: Record<string, string> = {
  shared: '同上游、同范围的账号共用一条轮换',
  sticky: '每个账号独占一条车道，尽量分配不同节点，不保证 IP 不同。车道已满时等待空位。',
  session: '本地 CLI 会话优先使用不同节点，最多 4 条车道；容量不足时复用。网关走第一条，不占会话名额。'
};

const SUMMARY_ICON = {
  success: <CheckCircleOutlined />,
  warning: <LoadingOutlined />,
  error: <CloseCircleOutlined />
} as const;

/**
 * 出口池的节点范围选择（账号出口弹窗里，模式 = 出口池时出现）：
 *   全部节点（内置池，默认）/ 订阅聚合的自建分组（可多选）/ 自选节点；策略 共享轮换 / 账号独占。
 * 每个节点显示真实出口位置与对该账号上游的判定，被拒的节点即使选了也不会被使用（车道只放行允许的节点）。
 */
export default function PoolScopePicker({ upstream, groups, poolReady, value, onChange, probing, onProbe }: PoolScopePickerProps) {
  const [country, setCountry] = useState('');
  const [query, setQuery] = useState('');
  const nodes = upstream?.nodes || [];
  const { scope, selected, missing, selectable, inScope } = useMemo(
    () => resolvePoolScope(nodes, value.scope), [nodes, value.scope]
  );
  // 只在引用实际升级时回填；不操作选择器直接保存也提交稳定 ID。
  useEffect(() => {
    if (scope !== value.scope) onChange({ ...value, scope });
  }, [scope, value, onChange]);
  const problem = poolScopeProblem(scope);
  const summaryText = !upstream
    ? { tone: 'success' as const, text: '没有单一上游：按每个账号所属上游的判定使用节点' }
    : describeScopeSummary(summarizeScope(inScope));
  const countries = useMemo(() => countriesOf(nodes), [nodes]);
  const visible = useMemo(() => nodes.filter((node) => {
    if (country && node.geo?.country !== country) return false;
    if (!query) return true;
    const needle = query.toLowerCase();
    return node.nodeId?.toLowerCase().includes(needle) || node.label.toLowerCase().includes(needle) || (node.geoText || '').toLowerCase().includes(needle);
  }), [nodes, country, query]);

  const setScope = (next: Partial<EgressPoolScope>) => onChange({ ...value, scope: { ...scope, ...next } });
  // 只合并本次发生变化的行，搜索、翻页和未解析的旧引用不参与反选。
  const toggleNodes = (rows: EgressUpstreamNode[], checked: boolean) => {
    const next = new Set(scope.nodes);
    for (const { nodeId } of rows) {
      if (!selectable(nodeId)) continue;
      if (checked) next.add(nodeId);
      else next.delete(nodeId);
    }
    setScope({ nodes: [...next] });
  };
  const usable = visible.filter((node) => selectable(node.nodeId) && isUsable(node.verdict.status));
  const probeTargets = inScope.filter((node) => selectable(node.nodeId) && node.verdict.source !== 'manual' && (
    scope.kind === 'nodes' || !node.evidence || node.evidence.expired
  )).map((node) => node.nodeId);
  const missingGroups = scope.groups.filter((id) => !groups.some((group) => group.id === id));

  const columns: ColumnsType<EgressUpstreamNode> = [
    {
      title: '节点',
      key: 'label',
      render: (_value, node) => <span className="egress-up-node-label">{node.label}</span>
    },
    {
      title: '真实出口',
      key: 'geo',
      width: 200,
      render: (_value, node) => node.geo?.country
        ? <span className="egress-up-geo">{countryFlag(node.geo.country)} {node.geo.country}{node.geo.city ? ` · ${node.geo.city}` : ''}</span>
        : <span className="egress-muted">暂无位置</span>
    },
    {
      title: '判定',
      key: 'verdict',
      width: 120,
      render: (_value, node) => {
        const verdict = describeVerdict(node.verdict);
        return (
          <Tooltip title={node.verdict.detail}>
            <Tag color={verdict.tone} className="egress-up-verdict">{verdict.label}</Tag>
          </Tooltip>
        );
      }
    }
  ];

  return (
    <div className="egress-up-picker">
      {!poolReady ? (
        <InlineNote tone="info" description="可在出口池面板全局启动，或保存绑定时尝试启动。无内核时仅支持可直接使用的 HTTP/SOCKS/SSH 节点。">
          出口池尚未就绪
        </InlineNote>
      ) : null}
      <div className="egress-up-row">
        <span className="egress-up-row-label">节点范围</span>
        <Segmented
          value={scope.kind}
          onChange={(kind) => setScope({ kind: kind as EgressPoolScope['kind'] })}
          options={[
            { label: '全部节点', value: 'all' },
            { label: `自建分组${groups.length ? ` ${groups.length}` : ''}`, value: 'groups', disabled: !groups.length && !scope.groups.length },
            { label: '自选节点', value: 'nodes', disabled: !nodes.length && !scope.nodes.length }
          ]}
        />
      </div>
      {scope.kind === 'groups' ? (
        <Select
          mode="multiple"
          allowClear
          className="egress-up-groups"
          placeholder="选择一个或多个自建分组（订阅聚合里维护）"
          value={scope.groups}
          onChange={(next) => setScope({ groups: next })}
          options={[
            ...groups.map((group) => ({ value: group.id, label: groupLabel(group) })),
            ...missingGroups.map((id) => ({ value: id, label: `${id}（当前不可见，保留）` }))
          ]}
          aria-label="自建分组"
        />
      ) : null}
      {scope.kind !== 'groups' && nodes.length > 0 ? (
        <div className="egress-up-nodes">
          <div className="egress-up-filter">
            <div className="egress-up-chips" role="group" aria-label="按出口国家筛选">
              <Tag.CheckableTag checked={!country} onChange={() => setCountry('')}>全部 {nodes.length}</Tag.CheckableTag>
              {countries.map((entry) => (
                <Tag.CheckableTag key={entry.code} checked={country === entry.code} onChange={(checked) => setCountry(checked ? entry.code : '')}>
                  {countryFlag(entry.code)} {entry.code} {entry.count}
                </Tag.CheckableTag>
              ))}
            </div>
            <Input
              size="small"
              allowClear
              prefix={<SearchOutlined />}
              placeholder="搜索节点 ID、名称或位置"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              aria-label="搜索节点"
            />
          </div>
          <Table
            size="small"
            rowKey={(node) => selectable(node.nodeId) ? node.nodeId : `unavailable:${node.name}`}
            className="egress-up-node-table"
            columns={columns}
            dataSource={visible}
            pagination={visible.length > 8 ? { pageSize: 8, showSizeChanger: false, size: 'small' } : false}
            rowSelection={scope.kind === 'nodes' ? {
              selectedRowKeys: [...selected],
              preserveSelectedRowKeys: true,
              getCheckboxProps: (node) => ({ disabled: !selectable(node.nodeId) }),
              onSelect: (node, checked) => toggleNodes([node], checked),
              onSelectAll: (checked, _rows, changed) => toggleNodes(changed, checked),
              onSelectMultiple: (checked, _rows, changed) => toggleNodes(changed, checked)
            } : undefined}
            rowClassName={(node) => (node.verdict.status === 'denied' ? 'egress-up-row-denied' : '')}
            locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的节点" /> }}
          />
          {scope.kind === 'nodes' ? (
            <div className="egress-up-select-actions">
              <Button
                size="small"
                type="link"
                disabled={usable.every((node) => selected.has(node.nodeId))}
                onClick={() => toggleNodes(usable, true)}
              >
                选中当前筛选里可用的
              </Button>
              <Button size="small" type="link" disabled={!visible.some((node) => selected.has(node.nodeId))} onClick={() => toggleNodes(visible, false)}>
                取消当前筛选的勾选
              </Button>
            </div>
          ) : null}
        </div>
      ) : null}
      {scope.kind === 'nodes' && (
        <div className="egress-up-select-actions">
          <Typography.Text type="secondary">已选 {scope.nodes.length} 个（含筛选外）</Typography.Text>
          {missing.length > 0 && (
            <>
              <Typography.Text type="warning">{missing.length} 个引用不可见或不唯一，保存时保留</Typography.Text>
              <Button size="small" type="link" onClick={() => setScope({ nodes: [...selected] })}>移除未定位引用</Button>
            </>
          )}
        </div>
      )}
      <div className="egress-up-row">
        <span className="egress-up-row-label">轮换策略</span>
        <Radio.Group
          value={value.strategy}
          onChange={(event) => onChange({ ...value, strategy: event.target.value })}
          optionType="button"
          buttonStyle="solid"
          size="small"
          options={[
            { value: 'shared', label: '共享轮换' },
            { value: 'sticky', label: '账号独占' },
            { value: 'session', label: '会话独占' }
          ]}
        />
        <Typography.Text type="secondary" className="egress-up-row-hint">
          {STRATEGY_HINTS[value.strategy] || STRATEGY_HINTS.shared}
        </Typography.Text>
      </div>
      <div className="egress-up-summary" data-tone={problem ? 'warning' : summaryText.tone} role="status">
        <span className="egress-up-summary-icon" aria-hidden="true">{SUMMARY_ICON[problem ? 'warning' : summaryText.tone]}</span>
        <span>{problem || (poolReady ? summaryText.text : '出口池启动后统计可用节点')}</span>
        <Tooltip title={probeTargets.length ? `经这些节点不带凭据请求一次 ${upstream?.host || '上游'}，记录能否访问` : '范围内没有待测节点'}>
          <Button
            size="small"
            icon={<ThunderboltOutlined />}
            loading={probing}
            disabled={!poolReady || !upstream || probeTargets.length === 0}
            onClick={() => onProbe(probeTargets.slice(0, 200))}
          >
            {scope.kind === 'nodes' ? '测试所选' : '测试未测节点'}{probeTargets.length > 200 ? '（前 200 个）' : ''}
          </Button>
        </Tooltip>
      </div>
    </div>
  );
}

import { useEffect, useMemo, useState } from 'react';
import { Empty, Input, Radio, Segmented, Select, Table, Tag, Tooltip } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { ApartmentOutlined, CheckCircleOutlined, CheckSquareOutlined, CloseCircleOutlined, GlobalOutlined, LoadingOutlined, SearchOutlined, ThunderboltOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import {
  countriesOf,
  describeScopeSummary,
  describeVerdict,
  groupLabel,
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
  shared: '同上游、同范围的账号共用一条轮换车道',
  sticky: '每个账号独占一条车道，尽量分配不同节点（不保证 IP 不同）；车道已满时等待空位',
  session: '本地 CLI 会话优先使用不同节点（最多 4 条车道）；网关走第一条，不占会话名额'
};

const COUNTRY_NAMES: Record<string, string> = {
  HK: '香港', TW: '台湾', MO: '澳门', CN: '中国大陆', JP: '日本', SG: '新加坡', KR: '韩国',
  US: '美国', CA: '加拿大', GB: '英国', DE: '德国', FR: '法国', NL: '荷兰', AU: '澳大利亚',
  MY: '马来西亚', TH: '泰国', PH: '菲律宾', TR: '土耳其', VN: '越南', IN: '印度'
};

const SUMMARY_ICON = {
  success: <CheckCircleOutlined />,
  warning: <LoadingOutlined />,
  error: <CloseCircleOutlined />
} as const;

/**
 * 出口池的节点范围选择（账号出口弹窗里，模式 = 出口池时出现）：
 * 第一屏先给出「范围方式 + 轮换策略 + 筛选搜索」，节点列表紧随其后；
 * 全部节点 = 自动使用池内允许节点（下方列表明确标注预览/测试）；
 * 自选节点 = 勾选模式（批量操作与筛选范围一一对应）。地区筛选用 ISO 代码徽标，不依赖国旗 emoji。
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
  const toggleNodes = (rows: EgressUpstreamNode[], checked: boolean) => {
    const next = new Set(scope.nodes);
    for (const { nodeId } of rows) {
      if (!selectable(nodeId)) continue;
      if (checked) next.add(nodeId);
      else next.delete(nodeId);
    }
    setScope({ nodes: [...next] });
  };
  const selectableVisible = visible.filter((node) => selectable(node.nodeId));
  const allVisibleSelected = selectableVisible.length > 0 && selectableVisible.every((node) => selected.has(node.nodeId));
  const anyVisibleSelected = selectableVisible.some((node) => selected.has(node.nodeId));
  const probeTargets = inScope.filter((node) => selectable(node.nodeId) && node.verdict.source !== 'manual' && (
    scope.kind === 'nodes' || !node.evidence || node.evidence.expired
  )).map((node) => node.nodeId);
  const missingGroups = scope.groups.filter((id) => !groups.some((group) => group.id === id));

  const columns: ColumnsType<EgressUpstreamNode> = [
    {
      title: '节点',
      key: 'label',
      render: (_value, node) => <span className="egress-up-node-label" title={node.nodeId}>{node.label}</span>
    },
    {
      title: '真实出口',
      key: 'geo',
      width: 190,
      render: (_value, node) => node.geo?.country
        ? (
          <span className="egress-up-geo egress-geo-cell">
            <span className="egress-region-code">{node.geo.country}</span>
            <span>{node.geo.city || node.geoText || ''}</span>
          </span>
        )
        : <span className="egress-muted">位置探测中</span>
    },
    {
      title: '判定',
      key: 'verdict',
      width: 110,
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

      <div className="egress-picker-head">
        <div className="egress-picker-line">
          <span className="egress-picker-label">节点范围</span>
          <Segmented
            value={scope.kind}
            onChange={(kind) => setScope({ kind: kind as EgressPoolScope['kind'] })}
            options={[
              { label: <span className="egress-seg-label"><GlobalOutlined /><span>全部节点</span></span>, value: 'all' },
              { label: <span className="egress-seg-label"><ApartmentOutlined /><span>{'自建分组' + (groups.length ? ' ' + groups.length : '')}</span></span>, value: 'groups', disabled: !groups.length && !scope.groups.length },
              { label: <span className="egress-seg-label"><CheckSquareOutlined /><span>自选节点</span></span>, value: 'nodes', disabled: !nodes.length && !scope.nodes.length }
            ]}
          />
        </div>
        <span className="egress-picker-count" data-emphasis={scope.kind === 'nodes' || undefined}>
          {scope.kind === 'nodes' ? '已选 ' + selected.size + ' 个' : '范围内 ' + inScope.length + ' 个节点'}
        </span>
      </div>
      {problem ? <div className="egress-scope-error" role="alert">{problem}</div> : null}

      <div className="egress-strategy-block">
        <div className="egress-picker-line">
          <span className="egress-picker-label">轮换策略</span>
          <Radio.Group
            className="egress-strategy-group"
            value={value.strategy}
            onChange={(event) => onChange({ ...value, strategy: event.target.value })}
            optionType="button"
            buttonStyle="solid"
            options={[
              { value: 'shared', label: '共享轮换' },
              { value: 'sticky', label: '账号独占' },
              { value: 'session', label: '会话独占' }
            ]}
          />
        </div>
        <div className="egress-strategy-hint">{STRATEGY_HINTS[value.strategy] || STRATEGY_HINTS.shared}</div>
      </div>

      {scope.kind === 'groups' ? (
        <div className="egress-groups-block">
          <div className="egress-picker-line">
            <span className="egress-picker-label">自建分组</span>
            <Select
              mode="multiple"
              allowClear
              className="egress-up-groups"
              placeholder="选择一个或多个自建分组（在订阅聚合里维护）"
              value={scope.groups}
              onChange={(next) => setScope({ groups: next })}
              options={[
                ...groups.map((group) => ({ value: group.id, label: groupLabel(group) })),
                ...missingGroups.map((id) => ({ value: id, label: id + '（当前不可见，保留）' }))
              ]}
              aria-label="自建分组"
            />
          </div>
        </div>
      ) : null}

      {scope.kind !== 'groups' && nodes.length > 0 ? (
        <div className="egress-node-browser">
          <div className="egress-browser-toolbar">
            <span className="egress-browser-hint">
              {scope.kind === 'all'
                ? '全部节点模式自动纳入允许节点；下方列表用于预览与按地区测试'
                : '自选模式：勾选要使用的节点（勾选状态跨筛选保留）'}
            </span>
            {scope.kind === 'nodes' ? (
              <div className="egress-batch-actions">
                <Button
                  size="small"
                  type="link"
                  disabled={selectableVisible.length === 0 || allVisibleSelected}
                  onClick={() => toggleNodes(selectableVisible, true)}
                >
                  勾选筛选结果
                </Button>
                <Button
                  size="small"
                  type="link"
                  disabled={!anyVisibleSelected}
                  onClick={() => toggleNodes(selectableVisible, false)}
                >
                  取消筛选勾选
                </Button>
                <Button
                  size="small"
                  type="link"
                  danger
                  disabled={scope.nodes.length === 0}
                  onClick={() => setScope({ nodes: [] })}
                >
                  清空全部已选
                </Button>
              </div>
            ) : null}
          </div>

          <div className="egress-filter-top">
            <span className="egress-filter-caption">地区筛选 · 显示 {visible.length}/{nodes.length} 个节点</span>
            <Input
              className="egress-search-input"
              allowClear
              prefix={<SearchOutlined />}
              placeholder="搜索节点 ID、名称或位置"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              aria-label="搜索节点"
            />
          </div>

          <div className="egress-region-chips" role="group" aria-label="按出口地区筛选">
            <button
              type="button"
              className="egress-region-chip"
              data-active={!country || undefined}
              onClick={() => setCountry('')}
            >
              <span>全部</span>
              <span className="egress-region-count">{nodes.length}</span>
            </button>
            {countries.map((entry) => (
              <button
                key={entry.code}
                type="button"
                className="egress-region-chip"
                data-active={country === entry.code || undefined}
                title={COUNTRY_NAMES[entry.code] || entry.code}
                onClick={() => setCountry(country === entry.code ? '' : entry.code)}
              >
                <span className="egress-region-code">{entry.code}</span>
                <span className="egress-region-count">{entry.count}</span>
              </button>
            ))}
          </div>

          <div className="egress-table-shell">
            <Table
              size="small"
              rowKey={(node) => selectable(node.nodeId) ? node.nodeId : 'unavailable:' + node.name}
              className="egress-up-node-table"
              columns={columns}
              dataSource={visible}
              pagination={visible.length > 8 ? { pageSize: 8, showSizeChanger: false } : false}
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
          </div>

          {scope.kind === 'nodes' && missing.length > 0 ? (
            <div className="egress-missing-row">
              <span>{missing.length} 个引用当前不可见或不唯一，保存时会保留</span>
              <Button size="small" type="link" onClick={() => setScope({ nodes: [...selected] })}>移除未定位引用</Button>
            </div>
          ) : null}
        </div>
      ) : null}

      <div className="egress-up-summary" data-tone={summaryText.tone} role="status">
        <span className="egress-up-summary-icon" aria-hidden="true">{SUMMARY_ICON[summaryText.tone]}</span>
        <span className="egress-up-summary-text">{poolReady ? summaryText.text : '出口池启动后统计可用节点'}</span>
        <Tooltip title={probeTargets.length ? '经这些节点不带凭据请求一次 ' + (upstream?.host || '上游') + '，记录能否访问' : '范围内没有待测节点'}>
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

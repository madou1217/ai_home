import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Drawer, List, Pagination, Popconfirm, Space, Tag, Tooltip, Typography } from 'antd';
import { CopyOutlined, DeleteOutlined, EditOutlined, LinkOutlined, PlusOutlined, ThunderboltOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { copyText } from '@/components/toolkit/proxy-pool/proxy-pool-utils';
import { aggregatorErrorText, chainIssue, describeChain, isManagedSource, MANAGED_SOURCE_HELP, MANAGED_SOURCE_PATH, nameWithFlag, responseErrorCode, skipReasonText } from './aggregator-presentation';
import ManualNodeModal from './ManualNodeModal';
import NodeChainModal from './NodeChainModal';
import { matchManualNodes, parseManualContent, removeManualNode, serializeManualNodes, upsertManualNode, type ManualNode } from './manual-nodes';
import { subscriptionAggregatorAPI } from './subscription-aggregator-api';
import styles from './SubscriptionAggregator.module.css';
import type { AggregatorLatency, AggregatorNodeOption, AggregatorProtocolForm, AggregatorSource, AggregatorSourceInput, AggregatorSourceNode } from './types';

const { Text } = Typography;

interface SourceNodesDrawerProps {
  source: AggregatorSource | null;
  forms: AggregatorProtocolForm[];
  width?: number | string;
  onClose: () => void;
  onSaveSource: (input: AggregatorSourceInput) => Promise<boolean>;
}

interface Row extends Pick<AggregatorSourceNode, 'managedBy' | 'available' | 'lifecycle' | 'error'> {
  key: string;
  /** 节点库里的 id（配前置节点用）；没对上节点库时为空串 */
  id: string;
  /** 连接身份（服务端下发）：延迟结果按它取，改名/重排都不漂 */
  nodeKey: string;
  name: string;
  protocol: string;
  server: string;
  port: number;
  flag: string;
  link: string;
  /** 链式代理的前置节点 id；空串表示直连 */
  chain: string;
  /** 手动节点在内容里的位置（可编辑）；其它来源为 -1 */
  index: number;
}

// 节点抽屉每页条数：订阅源可能有上万个节点，全量渲染会卡死（分页只渲染当前页）。
const PAGE_SIZE = 50;

function latencyTag(latency: AggregatorLatency | undefined) {
  if (!latency) return null;
  if (latency.ms === null) return <Tag>{latency.error === 'ETIMEDOUT' ? '超时' : '连不上'}</Tag>;
  const color = latency.ms < 200 ? 'success' : latency.ms < 500 ? 'warning' : 'error';
  return <Tag color={color}>{latency.ms} ms</Tag>;
}

/**
 * 订阅源的节点：名称、协议、地址与从服务器测的 TCP 延迟，可复制分享链接。
 * 手动节点源（内容是本系统的中立 JSON）可以在这里新增、编辑、删除节点。
 * 每个节点还能配「前置节点」（链式代理），前置自己也能有前置，形成多级链。
 */
export default function SourceNodesDrawer({ source, forms, width = 720, onClose, onSaveSource }: SourceNodesDrawerProps) {
  const [nodes, setNodes] = useState<AggregatorSourceNode[]>([]);
  const [chainNodes, setChainNodes] = useState<AggregatorNodeOption[]>([]);
  const [latency, setLatency] = useState<Record<string, AggregatorLatency>>({});
  const [loading, setLoading] = useState(false);
  const [measuring, setMeasuring] = useState(false);
  const [error, setError] = useState('');
  const [editing, setEditing] = useState<{ index: number; node: ManualNode | null } | null>(null);
  const [chainEditing, setChainEditing] = useState<{ id: string; name: string } | null>(null);
  const [page, setPage] = useState(1);
  const managed = Boolean(source && isManagedSource(source));
  const sourceId = source?.id;
  const content = !managed && source?.kind === 'local' ? source.content : undefined;
  const manualNodes = useMemo(() => parseManualContent(content), [content]);
  const [saving, setSaving] = useState(false);
  const [chainError, setChainError] = useState('');
  const latencyRequest = useRef(0);
  const chainRequest = useRef(0);
  const measure = useCallback(async (id: string, fresh: boolean) => {
    const request = ++latencyRequest.current;
    setMeasuring(true);
    try {
      const result = await subscriptionAggregatorAPI.measureLatency(id, fresh);
      if (request !== latencyRequest.current) return;
      if (!result.ok) throw new Error('测延迟失败');
      setLatency(result.results || {});
      setError('');
    } catch (measureError) {
      if (request === latencyRequest.current) setError(aggregatorErrorText(responseErrorCode(measureError), '测延迟失败'));
    } finally {
      if (request === latencyRequest.current) setMeasuring(false);
    }
  }, []);

  const reloadChainNodes = useCallback(async () => {
    const request = ++chainRequest.current;
    setChainError('');
    try {
      const result = await subscriptionAggregatorAPI.nodes();
      if (request !== chainRequest.current) return;
      if (!result.ok) throw new Error('读取节点链路失败');
      setChainNodes(result.nodes);
    } catch {
      if (request !== chainRequest.current) return;
      setChainNodes([]);
      setChainError('读取节点链路失败');
    }
  }, []);
  const chainIds = useMemo(() => {
    const seen = new Set<string>();
    const unique = new Set<string>();
    for (const { id } of chainNodes) {
      if (seen.has(id)) unique.delete(id);
      else unique.add(id);
      seen.add(id);
    }
    return unique;
  }, [chainNodes]);

  useEffect(() => {
    setEditing(null);
    setChainEditing(null);
    setPage(1);
  }, [sourceId]);

  useEffect(() => {
    if (!sourceId) return;
    setError('');
    setChainError('');
    setNodes([]);
    setChainNodes([]);
    setLatency({});
    setMeasuring(false);
    setLoading(true);
    let active = true;
    subscriptionAggregatorAPI.sourceNodes(sourceId)
      .then((result) => {
        if (!active) return;
        if (!result.ok) throw new Error('读取节点失败');
        setNodes(result.nodes);
        if (!managed && result.nodes.length) void measure(sourceId, false);
      })
      .catch((loadError) => { if (active) setError(aggregatorErrorText(responseErrorCode(loadError), '读取节点失败')); })
      .finally(() => { if (active) setLoading(false); });
    if (!managed) void reloadChainNodes();
    return () => {
      active = false;
      latencyRequest.current++;
      chainRequest.current++;
    };
  }, [managed, measure, reloadChainNodes, sourceId, content, source?.lastSyncedAt]);

  const rows = useMemo<Row[]>(() => {
    if (!manualNodes) return nodes.map((node) => ({ ...node, key: node.id, index: -1 }));
    const matches = matchManualNodes(manualNodes, nodes);
    return manualNodes.map((node, index) => {
      const stored = matches[index];
      return {
        key: stored?.id || `manual:${index}`,
        id: stored?.id || '',
        nodeKey: stored?.nodeKey || '',
        name: String(node.name || ''),
        protocol: node.protocol,
        server: String(node.server || ''),
        port: Number(node.port),
        flag: stored?.flag || '',
        link: stored?.link || '',
        chain: stored?.chain || '',
        index
      };
    });
  }, [manualNodes, nodes]);
  const fakeIp = Object.values(latency).some((item) => item?.fakeIp);
  // 只渲染当前页：订阅源上万个节点时，全量渲染会明显卡顿（切页/重测都卡）。
  const pageCount = Math.max(1, Math.ceil(rows.length / PAGE_SIZE));
  const safePage = Math.min(page, pageCount);
  const pagedRows = useMemo(
    () => rows.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE),
    [rows, safePage]
  );

  const saveManual = async (next: ManualNode[]) => {
    if (!source || managed || saving || !next.length) return false;
    setSaving(true);
    try {
      // 概览回读会更新 content 和 lastSyncedAt，由上面的 effect 统一刷新节点。
      return await onSaveSource({ id: source.id, revision: source.revision, name: source.name, kind: 'local', content: serializeManualNodes(next) });
    } finally {
      setSaving(false);
    }
  };

  const saveChain = async (chain: string) => {
    if (!chainEditing || managed || !chainIds.has(chainEditing.id)) throw new Error('无法唯一定位节点，请重新打开');
    const request = chainRequest.current;
    const result = await subscriptionAggregatorAPI.setNodeChain(chainEditing.id, chain);
    if (!result.ok || result.node?.id !== chainEditing.id || result.node.chain !== chain) {
      throw new Error(result.error?.trim() || '未能确认前置节点已保存');
    }
    if (request !== chainRequest.current) return true;
    setNodes((current) => current.map((node) => (node.id === chainEditing.id ? { ...node, chain } : node)));
    setChainNodes((current) => current.map((node) => (node.id === chainEditing.id ? { ...node, chain } : node)));
    return true;
  };

  const chainTag = (row: Row) => {
    if (!row.id || !row.chain) return null;
    if (!chainIds.has(row.id)) return <Tag>前置状态未知</Tag>;
    const path = describeChain(row.id, chainNodes);
    const issue = chainIssue(row.id, chainNodes);
    const label = path ? `前置 ${path}` : '前置节点已不存在';
    const tag = <Tag color={issue ? 'warning' : 'blue'}>{label}</Tag>;
    return issue ? <Tooltip title={skipReasonText(issue)}>{tag}</Tooltip> : tag;
  };

  return (
    <Drawer
      title={source ? `节点 · ${source.name}` : '节点'}
      open={Boolean(source)}
      onClose={onClose}
      width={width}
      destroyOnHidden
      extra={(
        <Space>
          {manualNodes ? <Button disabled={saving} icon={<PlusOutlined />} onClick={() => setEditing({ index: -1, node: null })}>添加节点</Button> : null}
          {managed ? (
            <Button icon={<LinkOutlined />} href={MANAGED_SOURCE_PATH}>管理 SSH 主机</Button>
          ) : (
            <Button icon={<ThunderboltOutlined />} loading={measuring} disabled={!source || loading || !nodes.length} onClick={() => source && void measure(source.id, true)}>测延迟</Button>
          )}
        </Space>
      )}
    >
      <Space direction="vertical" size={8} style={{ width: '100%' }}>
        {managed ? (
          <Text type="secondary">{MANAGED_SOURCE_HELP}；可用性由当前服务器的 SSH 运行环境报告。</Text>
        ) : (
          <>
            <Text type="secondary">延迟是从服务器到节点地址的 TCP 建连耗时，不经过节点，不代表代理一定可用。</Text>
            <Text type="secondary">前置节点（链式代理）：流量先经过前置，再由前置连到本节点；前置自己也能有前置，可以串成多级链。</Text>
          </>
        )}
        {!managed && fakeIp ? <Text type="warning">本机代理接管了 DNS（fake-ip），延迟是到本机代理的，不代表节点。</Text> : null}
        {error ? <Text type="danger">{error}</Text> : null}
        {chainError && <Text type="danger">{chainError} <Button type="link" size="small" onClick={() => void reloadChainNodes()}>重试</Button></Text>}
        {manualNodes?.length === 1 && <Text type="secondary">如需移除最后一个节点，请在订阅源列表中删除该源。</Text>}
        <List
          loading={loading}
          dataSource={pagedRows}
          locale={{ emptyText: manualNodes ? '还没有节点，点右上角「添加节点」' : '这个订阅源没有节点' }}
          renderItem={(row) => (
            <List.Item
              actions={[
                !managed && row.managedBy !== 'sshproxy' && row.link ? (
                  <Button key="copy" type="text" size="small" icon={<CopyOutlined />} aria-label={`复制 ${row.name} 的分享链接`} onClick={() => void copyText(row.link, '分享链接已复制')} />
                ) : null,
                !managed && row.managedBy !== 'sshproxy' && row.id ? (
                  <Tooltip key="chain" title="配置前置节点（链式代理）">
                    <Button
                      type="text"
                      size="small"
                      icon={<LinkOutlined />}
                      disabled={!chainIds.has(row.id) || saving}
                      aria-label={`配置 ${row.name} 的前置节点`}
                      onClick={() => setChainEditing({ id: row.id, name: row.name })}
                    />
                  </Tooltip>
                ) : null,
                row.index >= 0 && manualNodes ? (
                  <Button key="edit" disabled={saving || loading} type="text" size="small" icon={<EditOutlined />} aria-label={`编辑 ${row.name}`} onClick={() => setEditing({ index: row.index, node: manualNodes[row.index] })} />
                ) : null,
                row.index >= 0 && manualNodes && manualNodes.length > 1 ? (
                  <Popconfirm key="delete" title={`删除「${row.name}」？`} okText="删除" okButtonProps={{ danger: true }} onConfirm={() => saveManual(removeManualNode(manualNodes, row.index))}>
                    <Button type="text" size="small" disabled={saving} icon={<DeleteOutlined />} aria-label={`删除 ${row.name}`} />
                  </Popconfirm>
                ) : null
              ].filter(Boolean)}
            >
              <List.Item.Meta
                title={(
                  <Space size={6} wrap>
                    <span>{nameWithFlag(row.name, row.flag)}</span>
                    <Tag>{row.protocol}</Tag>
                    {managed || row.managedBy === 'sshproxy' ? (
                      <>
                        <Tag color={row.available ? 'success' : 'default'}>{row.available ? '可用' : '不可用'}</Tag>
                        {row.lifecycle && <Tag color={row.lifecycle === 'error' ? 'error' : row.lifecycle === 'connecting' ? 'processing' : 'success'}>{row.lifecycle === 'ready' ? '就绪' : row.lifecycle === 'connecting' ? '连接中' : '错误'}</Tag>}
                      </>
                    ) : (
                      <>
                        {!loading && !row.id ? <Tag>未唯一匹配节点库</Tag> : null}
                        {latencyTag(latency[row.nodeKey || row.id])}
                        {chainTag(row)}
                      </>
                    )}
                  </Space>
                )}
                description={(
                  <Space size={8} wrap>
                    <span>{row.server}:{row.port}{managed || row.managedBy === 'sshproxy' ? ' · 仅当前服务器' : ''}</span>
                    {row.error && <Text type="danger">{row.error}</Text>}
                  </Space>
                )}
              />
            </List.Item>
          )}
        />
        {rows.length > PAGE_SIZE && (
          <div className={styles.drawerPagination}>
            <Pagination
              size="small"
              align="end"
              current={safePage}
              pageSize={PAGE_SIZE}
              total={rows.length}
              showSizeChanger={false}
              showTotal={(total) => `共 ${total} 个节点 · 第 ${safePage}/${pageCount} 页`}
              onChange={setPage}
            />
          </div>
        )}
      </Space>
      <ManualNodeModal
        open={Boolean(editing)}
        title={editing?.node ? `编辑节点 · ${editing.node.name}` : '添加节点'}
        forms={forms}
        initial={editing?.node || null}
        width={width === '100%' ? '100%' : 720}
        onClose={() => setEditing(null)}
        onSubmit={async (node) => {
          if (!manualNodes || !editing || (editing.index >= 0 && editing.node !== manualNodes[editing.index])) {
            throw new Error('节点内容已变更，请重新打开编辑');
          }
          return saveManual(upsertManualNode(manualNodes, node, editing.index, rows[editing.index]?.id));
        }}
      />
      <NodeChainModal
        open={Boolean(chainEditing)}
        node={chainEditing}
        nodes={chainNodes}
        onSubmit={saveChain}
        onClose={() => setChainEditing(null)}
      />
    </Drawer>
  );
}

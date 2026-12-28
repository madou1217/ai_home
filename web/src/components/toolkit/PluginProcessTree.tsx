import { useCallback, useEffect, useMemo, useState } from 'react';
import { Empty, Input, Space, Spin, Tag, Tooltip, message } from 'antd';
import { CompressOutlined, DownOutlined, ExpandOutlined, ReloadOutlined, RightOutlined, SearchOutlined, StopOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { toolkitAPI } from '@/services/api';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';

// These flags explain why stop is disabled, not which process serves HTTP.
// The plugin marks itself and its ancestors as self, and the JS host as core.
const PROTECTED_LABEL: Record<string, string> = {
  self: '管理器进程链',
  core: '受保护',
  'unknown-command': '命令不可见',
  'attached-tmux': '终端附着',
  'protected-ancestor': '上级受保护',
  'protected-descendant': '下级受保护'
};

type ProcessNode = {
  pid: number;
  ppid: number;
  role: string;
  cpu: number;
  cpuAvg?: number;
  rssBytes: number;
  rss: string;
  etime: string;
  command: string;
  protected?: string;
  canStop?: boolean;
  children?: ProcessNode[];
};

type ProcessOrphan = {
  pid: number;
  ppid: number;
  role: string;
  cpu: number;
  rss: string;
  etime: string;
  command: string;
};

type ProcessSummary = {
  aihProcesses: number;
  nodeProcesses: number;
  nodeCountSource?: string;
  unidentifiedProcesses?: number;
  truncated?: number;
  cpu: number;
  rss: string;
  roots: number;
  orphanCount: number;
  nonAihNodeProcesses: number;
  systemMemory: string;
};

type ProcessTreeValue = {
  ok: boolean;
  generatedAt: string;
  summary: ProcessSummary;
  roots: ProcessNode[];
  orphans: ProcessOrphan[];
  message?: string;
};

type FlatRow = {
  node: ProcessNode;
  depth: number;
  childCount: number;
  expanded: boolean;
  orphan?: boolean;
};

type Props = {
  contributionId: string;
  summary?: Record<string, string>;
};

// Roles are supplied by the process plugin. A filename in the displayed
// command (e.g. mcp/server.mjs) is not proof of a service or its runtime.
const NODE_GROUPS = new Map(Object.entries({
  'node · plugin-host': '插件宿主',
  'node · launcher.js': '启动器',
  'node · desktop-commander': 'Desktop Commander',
  'node · desktop-commander · supervisor': 'Desktop Commander',
  'node · MCP': 'MCP',
  'node · xcodebuildmcp': 'Xcode MCP'
}));

function processRole(role: string) {
  const group = NODE_GROUPS.get(role);
  if (!group) return role;
  return `Node.js · ${group}${role.endsWith(' · supervisor') ? ' · 监督进程' : ''}`;
}

function processCounts(tree: ProcessTreeValue | null) {
  if (!tree || tree.summary.nodeCountSource !== 'executable') return null;
  let servers = 0;
  let nodes = 0;
  const groups = new Map<string, number>();
  const walk = (item: ProcessNode) => {
    if (item.role === 'Go · aih-server') servers++;
    if (item.role === 'node' || item.role.startsWith('node · ')) {
      const group = NODE_GROUPS.get(item.role) || '其他';
      groups.set(group, (groups.get(group) || 0) + 1);
      nodes++;
    }
    item.children?.forEach(walk);
  };
  tree.roots?.forEach(walk);
  // Do not claim a breakdown when the plugin knows more than the rows show.
  const breakdown = nodes === tree.summary.nodeProcesses
    ? [...groups].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([group, count]) => `${group} ${count}`).join(' · ')
    : '';
  return { servers, breakdown };
}

function collectExpandable(nodes: ProcessNode[], target: Set<number>) {
  for (const node of nodes) {
    const children = node.children || [];
    if (children.length) {
      target.add(node.pid);
      collectExpandable(children, target);
    }
  }
}

function ProcessRow({
  row,
  busyPid,
  onToggle,
  onStop
}: {
  row: FlatRow;
  busyPid: number | null;
  onToggle: (pid: number) => void;
  onStop: (node: ProcessNode) => void;
}) {
  const { node, depth, childCount, expanded, orphan } = row;
  const hasChildren = childCount > 0;
  const protectedReason = node.protected || '';
  const canStop = !orphan && node.canStop !== false && node.pid > 1 && !protectedReason;
  const cpuClass = node.cpu >= 50 ? 'plugin-tree-metric is-warn' : 'plugin-tree-metric';
  const rssClass = node.rssBytes >= 512 * 1024 * 1024 ? 'plugin-tree-metric is-danger' : 'plugin-tree-metric';

  return (
    <div
      className={'plugin-tree-grid plugin-tree-row' + (orphan ? ' is-orphan' : '')}
      role="treeitem"
      aria-level={depth + 1}
      aria-expanded={hasChildren ? expanded : undefined}
    >
      <div className="plugin-tree-label" style={{ paddingLeft: depth * 18 }}>
        {Array.from({ length: depth }).map((_, index) => (
          <span key={index} className="plugin-tree-guide" style={{ left: index * 18 + 8 }} />
        ))}
        {hasChildren ? (
          <button
            type="button"
            className="plugin-tree-toggle"
            aria-label={expanded ? '折叠' : '展开'}
            onClick={() => onToggle(node.pid)}
          >
            {expanded ? <DownOutlined /> : <RightOutlined />}
          </button>
        ) : (
          <span className="plugin-tree-toggle-spacer" />
        )}
        <div className="plugin-tree-copy">
          <span className="plugin-tree-role">{processRole(node.role)}</span>
          {protectedReason ? (
            <Tooltip title={protectedReason === 'self'
              ? '进程管理器及其上级进程不能从这里结束'
              : '此进程受保护，不能从这里结束'}>
              <Tag className="plugin-tree-protected">{PROTECTED_LABEL[protectedReason] || '受保护'}</Tag>
            </Tooltip>
          ) : null}
          {hasChildren ? <span className="plugin-tree-count">{childCount} 子</span> : null}
          {orphan ? <Tag color="orange">未归属</Tag> : null}
          {node.command ? <span className="plugin-tree-command" title={node.command}>{node.command}</span> : null}
        </div>
      </div>
      <span className="plugin-tree-metric">{node.pid || '—'}</span>
      <span className={cpuClass}>{node.cpu.toFixed(1)}%</span>
      <span className={rssClass}>{node.rss || '—'}</span>
      <span className="plugin-tree-metric">{node.etime || '—'}</span>
      <div className="plugin-tree-actions">
        {canStop ? (
          <Button
            size="small"
            danger
            icon={<StopOutlined />}
            loading={busyPid === node.pid}
            onClick={() => onStop(node)}
          >
            结束
          </Button>
        ) : null}
      </div>
    </div>
  );
}

export default function PluginProcessTree({ contributionId, summary }: Props) {
  const { target, isCurrent, confirm } = useDeviceOperationScope();
  const effectiveContributionId = contributionId || summary?.contributionId || 'aih.process-manager.command';
  const [tree, setTree] = useState<ProcessTreeValue | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [busyPid, setBusyPid] = useState<number | null>(null);
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const [query, setQuery] = useState('');

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const result = await toolkitAPI.invokeAihPlugin({
        contributionId: effectiveContributionId,
        value: {
          action: 'tree',
          sampleMs: 0,
          ...(effectiveContributionId === 'aih.process-manager.command' ? { compact: true } : {})
        },
        timeoutMs: 120000
      }, target);
      if (!isCurrent()) return;
      const value = result.value as ProcessTreeValue | undefined;
      if (!result.ok || !value || value.ok === false) {
        throw new Error(value?.message || result.message || '进程树读取失败');
      }
      setTree(value);
      setExpanded((previous) => {
        const next = new Set(previous);
        for (const root of value.roots || []) next.add(root.pid);
        return next;
      });
    } catch (reason) {
      if (!isCurrent()) return;
      setError(reason instanceof Error ? reason.message : '进程树读取失败');
    } finally {
      if (isCurrent()) setLoading(false);
    }
  }, [effectiveContributionId, isCurrent, target]);

  useEffect(() => {
    void load();
  }, [load]);

  const expandable = useMemo(() => {
    const target = new Set<number>();
    collectExpandable(tree?.roots || [], target);
    return target;
  }, [tree]);

  const filteredRoots = useMemo(() => {
    const text = query.trim().toLowerCase();
    if (!text || !tree) return tree?.roots || [];
    const filter = (node: ProcessNode): ProcessNode | null => {
      const children = (node.children || []).map(filter).filter(Boolean) as ProcessNode[];
      const hit = `${node.role} ${node.pid} ${node.command}`.toLowerCase().includes(text)
        || processRole(node.role).toLowerCase().includes(text);
      if (hit) return { ...node, children: node.children || [] };
      if (children.length) return { ...node, children };
      return null;
    };
    return (tree.roots || []).map(filter).filter(Boolean) as ProcessNode[];
  }, [tree, query]);

  const effectiveExpanded = useMemo(() => {
    if (!query.trim()) return expanded;
    return new Set([...expanded, ...expandable]);
  }, [expanded, expandable, query]);

  const rows = useMemo(() => {
    const output: FlatRow[] = [];
    const walk = (nodes: ProcessNode[], depth: number) => {
      for (const node of nodes) {
        const children = node.children || [];
        const open = effectiveExpanded.has(node.pid);
        output.push({ node, depth, childCount: children.length, expanded: open });
        if (open) walk(children, depth + 1);
      }
    };
    walk(filteredRoots, 0);
    return output;
  }, [filteredRoots, effectiveExpanded]);

  const orphans = tree?.orphans || [];
  const counts = useMemo(() => processCounts(tree), [tree]);
  const total = tree ? tree.summary.aihProcesses : Number(summary?.total || 0);
  // Old plugins counted native Codex/OpenCode and argv matches as well as Node.
  const nodeCount = tree ? tree.summary.nodeProcesses : Number(summary?.node);
  const byExecutable = (tree ? tree.summary : summary)?.nodeCountSource === 'executable';
  const unidentified = Number((tree ? tree.summary : summary)?.unidentifiedProcesses || 0);
  const cpu = tree ? tree.summary.cpu.toFixed(1) + '%' : summary?.cpu || '—';
  const rss = tree ? tree.summary.rss : summary?.rss || '—';
  const rootCount = tree ? tree.summary.roots : Number(summary?.roots || 0);
  const orphanCount = tree ? tree.summary.orphanCount : Number(summary?.orphans || 0);

  const toggle = (pid: number) => {
    setExpanded((previous) => {
      const next = new Set(previous);
      if (next.has(pid)) next.delete(pid);
      else next.add(pid);
      return next;
    });
  };

  const stopNode = (node: ProcessNode) => {
    confirm({
      title: '结束 ' + processRole(node.role) + ' (pid ' + node.pid + ')？',
      content: '将结束该进程及其全部后代。' + (node.command ? ' 命令：' + node.command.slice(0, 160) : ''),
      okText: '结束',
      okButtonProps: { danger: true },
      cancelText: '取消',
      onOk: async () => {
        setBusyPid(node.pid);
        try {
          const result = await toolkitAPI.invokeAihPlugin({
            contributionId: effectiveContributionId,
            value: { action: 'stop', pid: node.pid, confirmed: true },
            timeoutMs: 120000
          }, target);
          const value = result.value as { ok?: boolean; message?: string } | undefined;
          if (!result.ok || value?.ok === false) {
            message.error(value?.message || '结束进程失败');
            return;
          }
          message.success(value?.message || '已结束进程');
          await load();
        } catch (reason) {
          if (!isCurrent()) return;
          message.error(reason instanceof Error ? reason.message : '结束进程失败');
        } finally {
          setBusyPid(null);
        }
      }
    });
  };

  return (
    <section className="plugin-tree-panel">
      <header className="plugin-tree-head">
        <div className="plugin-tree-heading">
          <strong>进程树</strong>
          <span>{rootCount} 个根 · {orphanCount} 个未归属</span>
        </div>
        <div className="plugin-tree-summary">
          <span><b>{total}</b> 个进程（含子进程{tree?.summary.truncated ? '，已截断' : ''}）</span>
          {counts && counts.servers > 0 && (
            <Tooltip title="按进程树中的 aih-server 角色统计，不含 Codex 本地桥和辅助进程。">
              <span>Go · aih-server <b>{counts.servers}</b></span>
            </Tooltip>
          )}
          {Number.isFinite(nodeCount) && (
            <Tooltip title={byExecutable
              ? `按可执行文件统计，含工具的启动器和子进程，不代表主服务或会话数量。${unidentified ? `另有 ${unidentified} 个进程无法识别。` : ''}`
              : '旧版插件合并了 Node.js、Codex、OpenCode 和命令行匹配项，无法单独统计 Node.js。'}>
              <span>{byExecutable ? 'Node.js 进程' : '旧版混合计数'} <b>{nodeCount}</b>{counts?.breakdown && `（${counts.breakdown}）`}</span>
            </Tooltip>
          )}
          <span>CPU <b>{cpu}</b></span>
          <span>RSS <b>{rss}</b></span>
        </div>
        <Space size={6} wrap>
          <Input
            size="small"
            allowClear
            prefix={<SearchOutlined />}
            placeholder="筛选进程 / 命令 / PID"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            style={{ width: 190 }}
          />
          <Button size="small" icon={<ExpandOutlined />} onClick={() => setExpanded(new Set(expandable))}>展开全部</Button>
          <Button size="small" icon={<CompressOutlined />} onClick={() => setExpanded(new Set())}>折叠全部</Button>
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>刷新</Button>
        </Space>
      </header>

      {error ? (
        <div className="plugin-tree-error">
          <InlineNote tone="error" description={error} action={<Button size="small" onClick={() => void load()}>重试</Button>}>
            进程树读取失败
          </InlineNote>
        </div>
      ) : null}

      <div className="plugin-tree-scroll">
        <div className="plugin-tree-grid plugin-tree-header-row" aria-hidden>
          <span>进程 / 命令</span>
          <span>PID</span>
          <span>CPU</span>
          <span>内存</span>
          <span>运行</span>
          <span>操作</span>
        </div>
        <div role="tree" aria-label="aih 进程树">
          {loading && !tree ? (
            <div className="plugin-tree-loading"><Spin size="small" /> 正在读取进程树…</div>
          ) : rows.length ? (
            rows.map((row) => (
              <ProcessRow
                key={row.node.pid}
                row={row}
                busyPid={busyPid}
                onToggle={toggle}
                onStop={stopNode}
              />
            ))
          ) : (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={query ? '没有匹配的进程' : '当前没有 aih 进程'} />
          )}
        </div>

        {orphans.length ? (
          <div className="plugin-tree-orphans">
            <div className="plugin-tree-orphan-head">未归属候选 · {orphans.length} 个（父 PID 为 1，来源未确认，不计入上方进程数）</div>
            {orphans.map((orphan) => (
              <ProcessRow
                key={orphan.pid}
                row={{
                  node: { ...orphan, rssBytes: 0, canStop: false, protected: '', children: [] },
                  depth: 0,
                  childCount: 0,
                  expanded: false,
                  orphan: true
                }}
                busyPid={busyPid}
                onToggle={toggle}
                onStop={stopNode}
              />
            ))}
          </div>
        ) : null}
      </div>

      <footer className="plugin-tree-foot">
        <span>进程树含服务、插件和工具。查看已启动的 Provider 实例，请到应用看台。</span>
        <span>受保护的进程不能从这里结束。保护标记不代表服务类型。</span>
      </footer>
    </section>
  );
}

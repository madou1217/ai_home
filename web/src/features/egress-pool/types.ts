// 出口池面板的数据形状 —— 与 GET /v0/webui/egress-pool 对齐。

export type EgressNodeFailureKind = 'free_limit' | 'gate' | 'network' | 'ip_blocked';

export interface EgressPoolNodeProbe {
  ok: boolean;
  latencyMs: number;
  /** 到节点入口的 TCP 握手耗时（不含 TLS/代理协议），端到端延迟包含它。 */
  handshakeMs?: number;
  at: number;
  error?: string;
}

export interface EgressPoolNodeAccount {
  /** 当前车道占用不等于已经发生请求。 */
  active?: boolean;
  accountRef: string;
  uses: number;
  lastUsedAt: number;
}

export interface EgressPoolSummary {
  poolId: string;
  name: string;
  poolGroupId: string;
  groupName: string;
  enabled: boolean;
  nodeCount: number;
}

export interface EgressPoolNode {
  nodeId: string;
  /** 节点的全部归属，不限于当前筛选池。 */
  poolIds?: string[];
  name: string;
  identity: string;
  label: string;
  protocol: string;
  server: string;
  port: number;
  countryCode: string;
  countryFlag: string;
  uses: number;
  successes: number;
  failures: number;
  failuresByKind: Partial<Record<EgressNodeFailureKind, number>>;
  consecutiveFailures: number;
  lastUsedAt: number;
  lastSuccessAt: number;
  lastFailureAt: number;
  lastFailureKind: EgressNodeFailureKind | '';
  cooling: boolean;
  cooldownUntil: number;
  cooldownKind: EgressNodeFailureKind | '';
  cooldownRemainingMs: number;
  /** 被拦截策略挡住（延迟超阈值 / 探测不通 / 手动关闭）：不参与轮换与车道。 */
  blocked: boolean;
  blockedReason: string;
  blockedDetail: string;
  probe: EgressPoolNodeProbe | null;
  accounts: EgressPoolNodeAccount[];
}

export type EgressPoolEventType = 'switch' | 'cooldown' | 'recovered' | 'probe_failed' | 'blocked' | 'unblocked' | 'node_blocked' | 'node_unblocked';

export interface EgressPoolEvent {
  at: number;
  type: EgressPoolEventType;
  node: string;
  from?: string;
  kind?: EgressNodeFailureKind;
  reason?: string;
  cooldownMs?: number;
  accountRef?: string;
  model?: string;
  latencyMs?: number;
}

export interface EgressPoolStatus {
  enabled?: boolean;
  ready: boolean;
  starting?: boolean;
  proxyUrl: string;
  nodeCount: number;
  activeNodeIndex?: number;
  activeNode?: string;
  activeNodeId?: string;
  activeNodeLabel?: string;
  coolingCount?: number;
  laneSlots?: number;
  laneCount?: number;
  laneOverflowAccounts?: string[];
  reducedSessionAccounts?: string[];
  sharedFallbackAccounts?: string[];
  probeIntervalMs?: number;
  lastError?: string;
}

export interface EgressPoolBoundAccount {
  accountRef: string;
  provider: string;
  updatedAt: number;
}

/** 节点拦截策略（见 lib/runtime/egress-pool-node-policy.js）。 */
export interface EgressPoolNodePolicy {
  latency: { enabled: boolean; maxMs: number };
  unreachable: { enabled: boolean };
  disabledCount: number;
  summary: string;
}

export interface EgressPoolPagination {
  page: number;
  pageSize: number;
  total: number;
  pageCount: number;
}

export interface EgressPoolView {
  ok: boolean;
  available: boolean;
  /** 运行状态与当前出口始终是全局的。 */
  status: EgressPoolStatus | null;
  /** 分页视图返回完整的筛选目录，未归属节点也可以出现在全局列表。 */
  pools?: EgressPoolSummary[];
  nodes: EgressPoolNode[];
  events: EgressPoolEvent[];
  boundAccounts: EgressPoolBoundAccount[];
  /** 当前拦截策略；无池时为 null。 */
  nodePolicy: EgressPoolNodePolicy | null;
  /** 服务端分页信息（带 page 参数请求时才有；全量请求时为 undefined）。 */
  pagination?: EgressPoolPagination;
  /** 所选池内、关键词搜索前的各类别总数。 */
  nodeCounts?: Record<string, number>;
  /** 节点表版本指纹：没变时服务端回 304，前端沿用上一份数据。 */
  version?: string;
  serverTime: number;
}

export interface EgressPoolActionResult {
  ok: boolean;
  message?: string;
  error?: string;
  node?: string;
  blocked?: boolean;
  removed?: number;
  nodePolicy?: EgressPoolNodePolicy;
  results?: Array<{ name: string; ok: boolean; latencyMs?: number; handshakeMs?: number; error?: string }>;
}

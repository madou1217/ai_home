/** 订阅聚合器的前端类型，与 lib/cli/services/toolkit/subscription-aggregator 的接口同构。 */

/** 策略引用：proxy / auto / direct / reject，或 region:<id> / source:<subscriptionId> / preset:<id> / group:<自建组 id>。 */
export type AggregatorPolicy = string;

/** 策略组的策略：手动选择 / 延迟最低 / 故障转移 / 负载均衡。 */
export type AggregatorGroupType = 'select' | 'url-test' | 'fallback' | 'load-balance';

export type AggregatorLoadBalanceStrategy = 'consistent-hashing' | 'round-robin';

/** 自建策略组：套用的组（内置策略 / 地区 / 订阅源 / 其它自建组）在前，再加按名称规则或勾选选入的节点。 */
export interface AggregatorCustomGroup {
  id: string;
  name: string;
  type: AggregatorGroupType;
  members: AggregatorPolicy[];
  /** 新勾选按稳定节点 ID 保存；names 只保留未能唯一解析的旧引用。 */
  nodes: { include: string; exclude: string; nodeIds: string[]; names: string[] };
  /** 会测速的组：空串 / 0 表示沿用这份配置的测速地址与间隔 */
  testUrl?: string;
  interval?: number | null;
  /** 延迟最低：比当前成员快超过这么多毫秒才切换 */
  tolerance?: number | null;
  strategy?: AggregatorLoadBalanceStrategy;
}

export type AggregatorRuleType = 'DOMAIN' | 'DOMAIN-SUFFIX' | 'DOMAIN-KEYWORD' | 'IP-CIDR' | 'GEOSITE' | 'GEOIP';

/** 输出格式 id（mihomo、sing-box、surge…），可选值由服务端 catalog.formats 提供。 */
export type AggregatorFormat = string;

export interface AggregatorUserInfo {
  upload?: number;
  download?: number;
  total?: number;
  /** 秒级时间戳；0 或缺失表示不限期 */
  expire?: number;
}

/** remote：订阅地址；local：粘贴内容；managed：由运行时管理的本机出口（不导出）。 */
export type AggregatorSourceKind = 'remote' | 'local' | 'managed';

export interface AggregatorSource {
  revision?: string;
  id: string;
  name: string;
  kind: AggregatorSourceKind;
  /** 本地或受管来源为 null */
  url: string | null;
  /** 远程订阅自定义的 User-Agent；为空时用 catalog.defaultUserAgent */
  userAgent?: string | null;
  /** 本地订阅的节点内容 */
  content?: string;
  nodeCount: number;
  lastSyncedAt: number | null;
  userInfo: AggregatorUserInfo | null;
  /** false = 已停用：节点留在库里，但不进聚合订阅、不进出口池、也不再自动刷新。 */
  enabled: boolean;
}

/** 客户端拉取一次订阅的记录（服务端内存里保留最近 20 次）。 */
export interface AggregatorPull {
  at: number;
  clientId: string;
  clientName: string;
  format: AggregatorFormat;
  view: 'full' | 'nodes';
  nodes: number;
}

export interface AggregatorProfile {
  id: string;
  name: string;
  token: string;
  subscriptionPath: string;
  nodeCount?: number;
  recentPulls?: AggregatorPull[];
  sources: { all: boolean; subscriptionIds: string[]; includeManualNodes: boolean };
  filter: { include: string; exclude: string; protocols: string[] };
  naming: { sourcePrefix: boolean; renames: Array<{ pattern: string; replace: string }> };
  dedupe: boolean;
  groups: { regions: string[]; perSource: boolean; testUrl: string; testIntervalSec: number; custom: AggregatorCustomGroup[] };
  rules: {
    presets: Array<{ id: string; enabled: boolean; policy: AggregatorPolicy }>;
    custom: Array<{ type: AggregatorRuleType; value: string; policy: AggregatorPolicy }>;
    finalPolicy: AggregatorPolicy;
  };
  refreshHours: number;
  createdAt: number;
  updatedAt: number;
}

/** 解析预览：本地内容识别成的格式、会导入的节点与跳过的条目（不保存）。 */
export interface AggregatorSourcePreview {
  ok: boolean;
  /** clash / sing-box / xray / egern / wireguard / aih-json / sip008 / surge / quantumult-x / uri；base64 包裹时前缀 base64+ */
  format: string;
  nodes: Array<{ name: string; protocol: string; server: string; port: number; flag: string }>;
  skippedNodes: Array<{ name: string; reason: string }>;
  warnings: string[];
}

/** 手动填写节点的表单描述（服务端由协议插件的字段声明推出）。 */
export interface AggregatorProtocolForm {
  protocol: string;
  name: string;
  defaults: Record<string, unknown>;
  fields: Array<{
    key: string;
    label: string;
    /** suggest：可选也可手填；select：只能选 */
    control: 'text' | 'secret' | 'switch' | 'number' | 'tags' | 'select' | 'suggest';
    section: 'basic' | 'transport' | 'tls' | 'advanced';
    required: boolean;
    options?: Array<{ value: string | number; label: string }>;
  }>;
}

/** 订阅源里的节点；普通来源的 link 含凭据，受管来源永远为空串。 */
export interface AggregatorSourceNode {
  sourceNodeId?: string;
  id: string;
  /** 连接身份（服务端下发，持久且改名不漂）：延迟结果等跨层数据都按它取。 */
  nodeKey: string;
  name: string;
  protocol: string;
  server: string;
  port: number;
  flag: string;
  link: string;
  managedBy?: string;
  sshConnectionId?: string;
  available?: boolean;
  lifecycle?: 'ready' | 'connecting' | 'error';
  /** 受管节点的运行错误；不含临时凭据。 */
  error?: string;
  /** 链式代理的前置节点 id；空串表示直连 */
  chain: string;
}

/** 选「前置节点」用的节点条目：不含凭据与分享链接。 */
export interface AggregatorNodeOption {
  id: string;
  name: string;
  protocol: string;
  sourceId: string;
  /** 这个节点自己配的前置节点 id；空串表示直连 */
  chain: string;
}

/** 从服务器到节点地址的 TCP 建连耗时；fakeIp=true 时连到的是本机代理，结果不代表节点。 */
export interface AggregatorLatency {
  ms: number | null;
  error?: string;
  fakeIp: boolean;
  measuredAt: number;
}

export interface AggregatorProbePort {
  port: number;
  open: boolean;
  error?: string;
  latencyMs?: number;
  banner?: string;
  tls?: { alpn: string; names: string[]; issuer: string; selfSigned: boolean; validTo: string; sniMatch: boolean | null; proxyStatus: number };
  socks5?: 'none' | 'userpass' | 'rejected';
  httpStatus?: number;
  /** 可能的协议，按可能性排序 */
  candidates: string[];
  note: string;
}

export interface AggregatorProbeResult {
  ok: boolean;
  host: string;
  addresses: string[];
  dnsError?: string;
  fakeIp: boolean;
  ports: AggregatorProbePort[];
}

/** 保存订阅源：远程带 url（可选 userAgent），本地带 content；id 只在更新时带上。 */
export interface AggregatorSourceInput {
  revision?: string;
  id?: string;
  name: string;
  kind: Exclude<AggregatorSourceKind, 'managed'>;
  url?: string;
  userAgent?: string;
  content?: string;
  enabled?: boolean;
}

/** 可编辑字段（id 只在更新时带上，token/时间戳由服务端维护）。 */
export type AggregatorProfileInput = Omit<AggregatorProfile, 'token' | 'subscriptionPath' | 'nodeCount' | 'createdAt' | 'updatedAt' | 'id'> & {
  id?: string;
  updatedAt?: number;
  expectedUpdatedAt?: number;
};

export interface AggregatorPresetInfo {
  id: string;
  name: string;
  description: string;
  defaultPolicy: AggregatorPolicy;
  enabledByDefault: boolean;
}

export interface AggregatorRegionInfo {
  id: string;
  code: string;
  name: string;
  flag: string;
}

export interface AggregatorFormatInfo {
  id: AggregatorFormat;
  name: string;
  extension: string;
  /** 是否输出策略组与分流规则（Base64 / 链接列表 / JSON 只有节点） */
  groups: boolean;
  /** 这个格式的限制说明（例如「VLESS 等需要 Meta 系内核」），没有就不显示 */
  note?: string;
}

/** 一键导入：某个客户端的导入方式（深链接 / 下载配置 / 复制地址）。 */
export interface AggregatorImportClient {
  id: string;
  name: string;
  /** 同一个链接覆盖的具体 App（例如 Clash 系） */
  apps: string;
  /** 深链接的 URL Scheme；空表示没有导入链接 */
  scheme: string;
  /** 空表示由服务端按客户端 UA 选格式 */
  format: AggregatorFormat;
  view: '' | 'nodes';
  devices: Array<'desktop' | 'mobile'>;
  /** false：写法只见于第三方面板，待实测 */
  verified: boolean;
  /** 没有导入链接，下载托管配置后用客户端打开 */
  download: boolean;
  note: string;
  /** 这个客户端用的订阅地址 */
  url: string;
  /** 深链接；空表示复制地址或下载配置 */
  link: string;
}

export interface AggregatorImportLinks {
  ok: boolean;
  origin: string;
  /** 通用订阅地址（按 User-Agent 自动选格式） */
  url: string;
  clients: AggregatorImportClient[];
}

/** 本机安装检测：URL Scheme → 处理它的应用名；local=false 表示 WebUI 不在服务器这台机器上。 */
export interface AggregatorLocalClients {
  ok: boolean;
  local: boolean;
  handlers: Record<string, string | null>;
}

/** 服务端识别表里的客户端与它默认拿到的格式。 */
export interface AggregatorClientInfo {
  id: string;
  name: string;
  format: AggregatorFormat;
}

export interface AggregatorGroupTypeInfo {
  id: AggregatorGroupType;
  name: string;
  description: string;
}

export interface AggregatorLoadBalanceStrategyInfo {
  id: AggregatorLoadBalanceStrategy;
  name: string;
}

/** 编辑中（未保存）的配置会选中的节点：名称是改名、去重之后的最终名称。 */
export interface AggregatorDraftNode {
  /** 节点库里的 id（链式代理按它引用前置节点） */
  id: string;
  name: string;
  protocol: string;
  /** 识别出的地区 id；空串表示没识别出 */
  region: string;
  source: string;
  /** 链式代理的前置节点 id；空串表示直连 */
  chain: string;
}

export interface AggregatorCatalog {
  presets: AggregatorPresetInfo[];
  regions: AggregatorRegionInfo[];
  formats: AggregatorFormatInfo[];
  /** 按 User-Agent 自动识别的客户端 */
  clients: AggregatorClientInfo[];
  /** 节点库支持的全部协议（协议过滤的可选值） */
  protocols: string[];
  /** 远程订阅默认的 User-Agent */
  defaultUserAgent: string;
  ruleTypes: AggregatorRuleType[];
  groupTypes: AggregatorGroupTypeInfo[];
  loadBalanceStrategies: AggregatorLoadBalanceStrategyInfo[];
  /** 自动生成的组名，自建组不能用 */
  reservedGroupNames: string[];
  /** 手动填写节点的表单（每个协议一份） */
  protocolForms?: AggregatorProtocolForm[];
  /** 服务端规范化后的新建初始值 */
  defaultProfile: AggregatorProfileInput;
}

export interface AggregatorOverview {
  ok: boolean;
  profiles: AggregatorProfile[];
  sources: AggregatorSource[];
  manualNodeCount: number;
  catalog: AggregatorCatalog;
}

/**
 * 本机中转（内核边车：sing-box + mihomo）的状态：能不能用、有没有在跑、这次要中转几个节点。
 * 只有声明了 relayFallback 的输出格式（Clash 经典 / Premium、Surge）才可能有内容。
 */
export interface AggregatorRelayStatus {
  /** 这次请求明确要求了中转（链接 ?relay=1 或界面按钮）。 */
  requested?: boolean;
  /** 请求是不是来自本机。远端客户端走「绑可达地址 + 认证」形态，入口写它自己用的 Host。 */
  local?: boolean;
  remote?: boolean;
  /** 入口写进客户端配置时用的地址（远端 = 客户端用的 Host，本机 = 127.0.0.1）。 */
  advertiseHost?: string;
  /** 边车实际绑定的地址；远端场景下必须是可达地址，否则不给入口（fail-closed）。 */
  listenHost?: string;
  /** 入口是否需要认证（远端形态下恒为 true）。 */
  authRequired?: boolean;
  /** 需要放行的端口段（客户端要能连到它）。 */
  portRange?: string;
  available: boolean;
  active: boolean;
  /** 这次需要中转的节点数（目标格式/内核表达不了的协议）。0 表示这个格式不需要中转。 */
  candidates?: number;
  /** 已经在跑的本地入口数量。 */
  nodes: number;
  binary?: string;
  source?: string;
  version?: string;
  error?: string;
  detail?: string;
  skipped?: Array<{ nodeId: string; reason: string }>;
}

export interface AggregatorPreview {
  ok: boolean;
  content: string;
  format: AggregatorFormat;
  contentType: string;
  stats: {
    scoped: number;
    filtered: number;
    duplicates: number;
    nodes: number;
    skipped: number;
    groups: number;
    regions: number;
    rules: number;
  };
  skippedNodes: Array<{ name: string; reason: string }>;
  warnings: string[];
  userInfo: AggregatorUserInfo | null;
  /** 模拟的客户端（预览时选了客户端才有） */
  client?: { id: string; name: string } | null;
  view?: 'full' | 'nodes';
  /** 本机中转这次的状态（见 AggregatorRelayStatus）。 */
  relay?: AggregatorRelayStatus;
}

/** 规则测试：命中的规则来自哪里（内置私有地址 / 第几条自定义规则 / 哪个预设 / 漏网之鱼）。 */
export type AggregatorRuleOrigin =
  | { kind: 'private' }
  | { kind: 'custom'; index: number }
  | { kind: 'preset'; id: string }
  | { kind: 'final' };

/** 规则测试结果：命中的规则，以及顺着「手动选择」组默认成员走过的组。 */
export interface AggregatorRouteTrace {
  ok: boolean;
  target: { kind: 'domain' | 'ip'; value: string };
  /** type：domain / domain-suffix / domain-keyword / ip-cidr / geosite / geoip / final */
  rule: { origin: AggregatorRuleOrigin | null; type: string; value: string };
  groups: Array<{ name: string; type: AggregatorGroupType; members: string[]; memberCount: number }>;
  /** 走到底是直连 / 拒绝 / 某个节点；停在会自动选择的组时为 null */
  end: { kind: 'direct' | 'reject' | 'node'; name: string } | null;
  /** 下载失败、没参与判断的规则集（geosite:xxx） */
  unavailable: string[];
  checked: number;
}

export interface AggregatorSyncResult {
  ok: boolean;
  count?: number;
  error?: string;
  message?: string;
  /** 远程订阅的拉取已交给后台任务（进度走 SSE），保存时不等结果。 */
  pending?: boolean;
}

export interface AggregatorSourceSaveResult {
  ok: boolean;
  subscription: AggregatorSource;
  sync?: AggregatorSyncResult;
  job?: AggregatorSyncJob | null;
  error?: string;
}

/** 一个订阅源在同步任务里的状态（每个源各自出结果，一个失败不影响其它）。 */
export type AggregatorSyncItemState = 'queued' | 'running' | 'succeeded' | 'failed';

export interface AggregatorSyncJobItem {
  sourceId: string;
  name: string;
  state: AggregatorSyncItemState;
  startedAt: number | null;
  finishedAt: number | null;
  count: number;
  error: string;
  message: string;
}

/** 异步同步任务：开始即返回，之后经 /sources/sync/watch 推送进度。partial = 部分成功。 */
export interface AggregatorSyncJob {
  id: string;
  taskName: string;
  status: 'queued' | 'running' | 'succeeded' | 'partial' | 'failed';
  counts: { total: number; done: number; failed: number; succeeded: number };
  items: AggregatorSyncJobItem[];
  createdAt: number;
  updatedAt: number;
  finishedAt: number | null;
}

export interface AggregatorSyncStartResult {
  ok: boolean;
  job?: AggregatorSyncJob;
  /** 这个源已在进行中的任务里，返回的是那个任务。 */
  reused?: boolean;
  error?: string;
}

/** 扫描到的本机客户端订阅。imported = 订阅地址与已有订阅源相同。 */
export interface AggregatorLocalCandidate {
  id: string;
  clientId: string;
  clientName: string;
  name: string;
  url: string;
  file: string;
  updatedAt?: number;
  imported: boolean;
  importedSourceId: string;
  importedSourceName: string;
}

export interface AggregatorLocalScan {
  ok: boolean;
  platform: string;
  /** 每个看过的客户端：找到几条、有没有出错（没装 = 0 条、无错）。 */
  clients: Array<{ id: string; name: string; found: number; error: string }>;
  candidates: AggregatorLocalCandidate[];
  error?: string;
}

export interface AggregatorLocalImportResult {
  ok: boolean;
  imported: Array<{ id: string; name: string; url: string; clientId: string; clientName: string }>;
  skipped: Array<{ id: string; name: string; reason: string }>;
  job: AggregatorSyncJob | null;
  error?: string;
}

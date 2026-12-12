import api from '@/services/api';
import { requestPluginControlJson } from '@/services/plugin-control-client';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { fetchAuthorizedWebUiResource, resolveActiveTransportTarget } from '@/services/webui-auth-transport';

/** 本机代理入口会话状态；URL 含租约凭据，只在管理面展示。 */
export interface ProxyServeSession {
  running: boolean;
  pid?: number;
  selector?: string;
  name?: string;
  httpUrl?: string;
  socks5Url?: string;
  startedAt?: number;
  error?: string;
  /** server = 本机管理面；ssh-peer = 经已保存 SSH 连接；fabric = 经 Fabric 对等节点。 */
  transport?: 'server' | 'ssh-peer' | 'fabric';
  peer?: string;
  via?: string;
  fabric?: string;
  fabricPath?: string;
  allowRelay?: boolean;
  /** 对等链路的路径证据；本机 Server 模式为空。 */
  path?: {
    mode?: 'direct-p2p' | 'peer-relay' | 'fabric-direct' | 'fabric-relay' | 'unknown' | string;
    confidence?: string;
    source?: string;
    evidenceSource?: string;
    path?: string;
    pathId?: string;
    transport?: string;
    relayBytes?: number;
  };
}

/** GET /webui/proxy-serve 的视图。 */
export interface ProxyServeView {
  ok: boolean;
  session: ProxyServeSession;
  cliAvailable: boolean;
  cliReason?: string;
}

export interface ProxyServeStartInput {
  selector: string;
  transport?: 'server' | 'ssh-peer' | 'fabric';
  noSocks?: boolean;
  /** 入口端口；0 表示随机。默认 6152/6153。 */
  httpPort?: number;
  socksPort?: number;
  /** 匿名 loopback 入口（默认 true）；false 时恢复 Basic 认证。 */
  anonymous?: boolean;
  /** 非空时用该 SSH 连接借用远端 AIH 的入口；远端管理密钥不出对端。 */
  peer?: string;
  peerVia?: string;
  peerAih?: string;
  /** Fabric 传输模式下指定的对等节点、路径 ID 与中继回退策略（与 webuiproxyserveapi 合同严格对齐）。 */
  fabric?: string;
  fabricPath?: string;
  allowRelay?: boolean;
}

export interface ProxyServeFabricPeer {
  node: string;
  state: string;
  epoch: number;
}

export interface ProxyServeFabricPath {
  id: string;
  target: string;
  service: string;
  transport: string;
  endpoint: string;
  mode: string;
  evidenceSource?: string;
  relayBytes?: number;
}

export interface ProxyServeFabricSnapshot {
  peers: ProxyServeFabricPeer[];
  paths: ProxyServeFabricPath[];
}

export interface ProxyServeSSHConnection {
  id: string;
  label: string;
  host: string;
  port: number;
  user: string;
}

/** 常驻服务视图；selector/noSocks 只来自本机安装记录，不回显 URL。 */
export interface ProxyServeService {
  installed: boolean;
  loaded: boolean;
  pid?: number;
  label?: string;
  file?: string;
  log?: string;
  selector?: string;
  noSocks?: boolean;
  error?: string;
}

const BASE = '/webui/proxy-serve';

export const proxyServeAPI = {
  async view(target?: WebUiTransportTarget): Promise<ProxyServeView> {
    return requestPluginControlJson('/v1/management' + BASE, {}, target);
  },
  async start(input: ProxyServeStartInput, target?: WebUiTransportTarget): Promise<ProxyServeView> {
    const response = await requestPluginControlJson<{ ok: boolean; session: ProxyServeSession }>(
      '/v1/management' + BASE + '/start', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input)
      }, target
    );
    return { ...response, cliAvailable: true };
  },
  async stop(): Promise<ProxyServeView> {
    const response = await api.post<{
      ok: boolean;
      session: ProxyServeSession;
    }>(`${BASE}/stop`, {});
    return {
      ok: response.data.ok,
      session: response.data.session,
      cliAvailable: true
    };
  },
  async serviceStatus(): Promise<ProxyServeService> {
    const response = await api.get<{ ok: boolean; service: ProxyServeService }>(`${BASE}/service`);
    return response.data.service;
  },
  async installService(input: ProxyServeStartInput): Promise<ProxyServeService> {
    const response = await api.post<{
      ok: boolean;
      service: ProxyServeService;
    }>(`${BASE}/service/install`, input);
    return response.data.service;
  },
  async uninstallService(): Promise<ProxyServeService> {
    const response = await api.post<{
      ok: boolean;
      service: ProxyServeService;
    }>(`${BASE}/service/uninstall`, {});
    return response.data.service;
  },
  async listSSHConnections(): Promise<ProxyServeSSHConnection[]> {
    const response = await api.get<{
      ok: boolean;
      connections?: ProxyServeSSHConnection[];
    }>('/webui/ssh-connections');
    return Array.isArray(response.data.connections) ? response.data.connections : [];
  },
  async listFabricSnapshot(): Promise<ProxyServeFabricSnapshot> {
    const response = await fetchAuthorizedWebUiResource(
      '/v1/management/network-fabric/snapshot',
      { method: 'GET', cache: 'no-store', credentials: 'omit', redirect: 'error' },
      resolveActiveTransportTarget()
    );
    if (!response.ok) {
      throw new Error(`Fabric 拓扑不可用（HTTP ${response.status}）`);
    }
    const payload = await response.json() as {
      peers?: Array<{ Node?: string; State?: string; Epoch?: number }>;
      paths?: Array<{
        ID?: string;
        PathID?: string;
        Target?: string;
        Service?: string;
        Transport?: string;
        Endpoint?: string;
        Mode?: string;
        EvidenceSource?: string;
        evidenceSource?: string;
        RelayBytes?: number;
        relayBytes?: number;
      }>;
    };
    const peers = (Array.isArray(payload.peers) ? payload.peers : [])
      .filter((item) => typeof item.Node === 'string' && item.Node)
      .map((item) => ({
        node: String(item.Node),
        state: String(item.State || ''),
        epoch: Number(item.Epoch || 0)
      }));
    const paths = (Array.isArray(payload.paths) ? payload.paths : [])
      .filter((item) => typeof (item.PathID || item.ID) === 'string')
      .map((item) => ({
        id: String(item.PathID || item.ID),
        target: String(item.Target || ''),
        service: String(item.Service || ''),
        transport: String(item.Transport || ''),
        endpoint: String(item.Endpoint || ''),
        mode: String(item.Mode || ''),
        evidenceSource: item.EvidenceSource || item.evidenceSource,
        relayBytes: typeof item.RelayBytes === 'number'
          ? item.RelayBytes
          : typeof item.relayBytes === 'number'
            ? item.relayBytes
            : undefined
      }));
    return { peers, paths };
  }
};

export function describeProxyServeError(error: unknown): string {
  const response = (error as { response?: { data?: { message?: string; error?: string } } })?.response;
  return response?.data?.message || response?.data?.error || (error instanceof Error ? error.message : '请求失败');
}

/** 本机应用列表项（与 alt+space 工作台同一目录）。 */
export interface LocalApp {
  id: string;
  name: string;
  subtitle?: string;
  path: string;
  kind: string;
  icon?: string;
  terminal?: boolean;
  /** chromium = 浏览器参数；environment = 环境变量（应用可能忽略）。 */
  proxyMode: 'chromium' | 'environment';
  proxyLabel: string;
}

export interface LocalAppsResponse {
  ok: boolean;
  platform?: string;
  generatedAt?: number;
  apps: LocalApp[];
}

export interface LocalAppLaunchInput {
  /** 应用目录中的稳定 ID；未传时回退到名称查询。 */
  id?: string;
  query?: string;
  proxy: boolean;
  proxyUrl?: string;
}

/** 本机应用：列表 + 只给本次实例挂代理启动。 */
export const appsAPI = {
  async list(): Promise<LocalApp[]> {
    const response = await api.get<LocalAppsResponse>('/webui/apps');
    return response.data.apps || [];
  },
  async launch(input: LocalAppLaunchInput): Promise<{ app: LocalApp; proxyUrl: string; proxyLabel: string }> {
    const response = await api.post<{ ok: boolean; app: LocalApp; proxyUrl: string; proxyLabel: string }>(
      '/webui/apps/launch',
      input
    );
    return {
      app: response.data.app,
      proxyUrl: response.data.proxyUrl,
      proxyLabel: response.data.proxyLabel || response.data.app.proxyLabel
    };
  }
};

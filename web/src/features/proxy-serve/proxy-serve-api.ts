import { appDeskAPI } from '@/features/app-desk/app-desk-api';
import { requestPluginControlJson } from '@/services/plugin-control-client';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { fetchAuthorizedWebUiResource } from '@/services/webui-auth-transport';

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
  /** 入口端口；0 使用默认值 6152/6153。 */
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
  running?: boolean;
  autoStartEnabled?: boolean;
  pid?: number;
  label?: string;
  platform?: string;
  backend?: string;
  unitKind?: string;
  file?: string;
  log?: string;
  selector?: string;
  noSocks?: boolean;
  httpPort?: number;
  socksPort?: number;
  error?: string;
}

/** 常驻服务单元文件视图：macOS plist / Linux systemd unit / Windows 启动脚本。 */
export interface ProxyServiceUnitView {
  platform: string;
  backend?: string;
  unitKind?: string;
  format: string;
  label: string;
  path: string;
  content: string;
  exists: boolean;
  editable: boolean;
  running?: boolean;
  autoStartEnabled?: boolean;
}

export type ProxyServiceControlAction = 'start' | 'stop' | 'restart' | 'enable' | 'disable';

const BASE = '/v1/management/webui/proxy-serve';

function post<T>(suffix: string, body: object, target?: WebUiTransportTarget) {
  return requestPluginControlJson<T>(BASE + suffix, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
  }, target);
}

type SessionResponse = Pick<ProxyServeView, 'ok' | 'session'>;
type ServiceResponse = { service: ProxyServeService };

export const proxyServeAPI = {
  async view(target?: WebUiTransportTarget): Promise<ProxyServeView> {
    return requestPluginControlJson(BASE, {}, target);
  },
  async start(input: ProxyServeStartInput, target?: WebUiTransportTarget): Promise<ProxyServeView> {
    const response = await post<SessionResponse>('/start', input, target);
    return { ...response, cliAvailable: true };
  },
  async stop(target: WebUiTransportTarget): Promise<ProxyServeView> {
    const response = await post<SessionResponse>('/stop', {}, target);
    return { ...response, cliAvailable: true };
  },
  async serviceStatus(target: WebUiTransportTarget): Promise<ProxyServeService> {
    return (await requestPluginControlJson<ServiceResponse>(`${BASE}/service`, {}, target)).service;
  },
  async installService(input: { selector: string; noSocks: boolean; httpPort?: number; socksPort?: number }, target: WebUiTransportTarget): Promise<ProxyServeService> {
    return (await post<ServiceResponse>('/service/install', input, target)).service;
  },
  async controlService(action: ProxyServiceControlAction, target?: WebUiTransportTarget): Promise<ProxyServeService> {
    return (await post<ServiceResponse>('/service/control', { action }, target)).service;
  },
  async serviceUnit(target?: WebUiTransportTarget): Promise<ProxyServiceUnitView> {
    return (await requestPluginControlJson<{ unit: ProxyServiceUnitView }>(BASE + '/service/unit', { method: 'GET' }, target)).unit;
  },
  async serviceUnitDefault(target?: WebUiTransportTarget): Promise<ProxyServiceUnitView> {
    return (await requestPluginControlJson<{ unit: ProxyServiceUnitView }>(BASE + '/service/unit/default', { method: 'GET' }, target)).unit;
  },
  async saveServiceUnit(content: string, apply: boolean, target?: WebUiTransportTarget): Promise<ProxyServeService> {
    return (await post<ServiceResponse>('/service/unit/save', { content, apply }, target)).service;
  },
  async uninstallService(target: WebUiTransportTarget): Promise<ProxyServeService> {
    return (await post<ServiceResponse>('/service/uninstall', {}, target)).service;
  },
  async listSSHConnections(target: WebUiTransportTarget): Promise<ProxyServeSSHConnection[]> {
    const response = await requestPluginControlJson<{ connections?: ProxyServeSSHConnection[] }>(
      '/v1/management/webui/ssh-connections', {}, target
    );
    return Array.isArray(response.connections) ? response.connections : [];
  },
  async listFabricSnapshot(target: WebUiTransportTarget): Promise<ProxyServeFabricSnapshot> {
    const response = await fetchAuthorizedWebUiResource(
      '/v1/management/network-fabric/snapshot',
      { method: 'GET', cache: 'no-store', credentials: 'omit', redirect: 'error' },
      target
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

// Use the same local management path and one-shot submission as the desk.
export type { LocalApp, LocalAppLaunchInput } from '@/features/app-desk/app-desk-api';
export const appsAPI = { list: appDeskAPI.listApps, launch: appDeskAPI.launchApp };

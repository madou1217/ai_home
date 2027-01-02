export type TrafficCategory =
  | 'relay'
  | 'native_cli'
  | 'internal_oauth'
  | 'internal_usage'
  | 'internal_models'
  | 'internal_probe'
  | 'internal_other';

export interface NetworkTraceRecord {
  id: number;
  timestampMs: number;
  startedAtMs: number;
  requestId: string;
  category: TrafficCategory | string;
  provider: string;
  accountRef: string;
  sessionId: string;
  model: string;
  method: string;
  targetHost: string;
  endpoint: string;
  transport: string;
  egressMode: string;
  egressProxy: string;
  egressNodeId: string;
  egressNodeName: string;
  egressExitIp: string;
  egressRegion: string;
  hostRouteHint: string;
  statusCode: number;
  errorCode: string;
  errorDetail: string;
  durationMs: number;
  dnsMs: number;
  tlsMs: number;
  ttfbMs: number;
  txBytes: number;
  rxBytes: number;
  txBps: number;
  rxBps: number;
}

export interface InFlightRequest {
  id: string;
  requestId: string;
  category: string;
  provider: string;
  accountRef: string;
  sessionId: string;
  model: string;
  method: string;
  targetHost: string;
  endpoint: string;
  transport: string;
  egressMode: string;
  egressProxy: string;
  egressNodeId: string;
  egressNodeName: string;
  egressExitIp: string;
  egressRegion: string;
  hostRouteHint: string;
  startedAtMs: number;
  elapsedMs: number;
  ttfbMs: number;
  txBytes: number;
  rxBytes: number;
  txBps: number;
  rxBps: number;
}

export interface PoolConnection {
  id: string;
  accountRef: string;
  provider: string;
  lane: string;
  lanePort?: number;
  nodeTag: string;
  nodeId: string;
  nodeLabel: string;
  exitIp: string;
  region: string;
  targetHost: string;
  destination: string;
  network: string;
  chains: string[];
  rule: string;
  startedAtMs: number;
  upload: number;
  download: number;
  uploadBps: number;
  downloadBps: number;
}

export interface HostNetworkSnapshot {
  poolRunning: boolean;
  poolCore: string;
  poolCoreVersion: string;
  poolNodesReady: number;
  systemProxyEnabled: boolean;
  systemProxyUrl: string;
  systemProxySource: string;
  externalTunState: string;
  externalTunOwner: string;
  uploadBps: number;
  downloadBps: number;
  uploadTotal: number;
  downloadTotal: number;
}

export interface NetworkLiveSnapshot {
  ok: boolean;
  generatedAtMs: number;
  host: HostNetworkSnapshot;
  inFlight: InFlightRequest[];
  poolConnections: PoolConnection[];
}

export interface CategoryCount {
  key: string;
  count: number;
}

export interface NetworkTrafficSummary {
  total: number;
  succeeded: number;
  failed: number;
  avgTtfbMs: number;
  totalTxBytes: number;
  totalRxBytes: number;
  avgTxBps: number;
  avgRxBps: number;
  byCategory: CategoryCount[];
  byEgressMode: CategoryCount[];
}

export interface NetworkTrafficQuery {
  category?: string;
  provider?: string;
  accountRef?: string;
  egressMode?: string;
  status?: string;
  search?: string;
  cursor?: string;
  limit?: number;
  fromMs?: number;
  toMs?: number;
}

export interface NetworkTrafficResponse {
  ok: boolean;
  items: NetworkTraceRecord[];
  nextCursor: string;
  summary: NetworkTrafficSummary;
}

export interface VerifyModeEntry {
  mode: string;
  label: string;
  status: 'ok' | 'fail_closed' | 'unavailable' | 'error' | string;
  detail: string;
  route: string;
  proxyUsed: string;
  exitIp: string;
  region: string;
  latencyMs: number;
  speedBps: number;
  caveat: string;
}

export interface VerifyModesResponse {
  ok: boolean;
  checkedAtMs: number;
  modes: VerifyModeEntry[];
}

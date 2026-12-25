import type { SessionProtocolCapability } from '@/services/api';
import { requestPluginControlJson } from '@/services/plugin-control-client';
import { isSameServerOrigin, type WebUiTransportTarget } from '@/services/webui-auth-transport';

export type ProtocolReceiptStatus = 'accepted' | 'steered' | 'held' | 'unconfirmed' | string;

export interface ProtocolDeliveryRecord {
  id: string;
  requestId: string;
  from: string;
  body: string;
  protocol: string;
  receiptStatus: ProtocolReceiptStatus;
  protocolMessageId?: string;
  targetSessionId?: string;
  turnId?: string;
  sentAt: string;
  detail?: string;
}

export interface ProtocolSendReceipt {
  ok: boolean;
  protocol: string;
  receiptStatus: ProtocolReceiptStatus;
  protocolMessageId?: string;
  targetSessionId?: string;
  turnId?: string;
  sentAt: string;
  detail?: string;
}

export interface ProtocolTargetSnapshot {
  ok: boolean;
  targetKey: string;
  supported: boolean;
  endpoint: SessionProtocolCapability | null;
  deliveries: ProtocolDeliveryRecord[];
  reason?: string;
}

export interface SendProtocolResult {
  ok: boolean;
  targetKey: string;
  receipt: ProtocolSendReceipt;
  delivery: ProtocolDeliveryRecord;
}

function targetEndpoint(key: string) {
  return `/v0/webui/session-protocol/targets/${encodeURIComponent(key)}`;
}

function headers(target: WebUiTransportTarget) {
  const result = new Headers();
  if (target.isRemote) {
    if (!target.remoteEndpoint || isSameServerOrigin(target.remoteEndpoint, window.location.origin)) {
      throw new Error('无法确认远端设备地址');
    }
    result.set('x-aih-expected-endpoint', target.remoteEndpoint);
  }
  return result;
}

export async function readProtocolTarget(target: WebUiTransportTarget, key: string, signal: AbortSignal) {
  const result = await requestPluginControlJson<ProtocolTargetSnapshot>(
    targetEndpoint(key),
    { signal, headers: headers(target), redirect: 'error' },
    target,
  );
  if (!result?.ok || result.targetKey !== key || !Array.isArray(result.deliveries)) {
    throw new Error('无法核对目标会话协议状态');
  }
  return result;
}

export async function sendProtocolMessage(
  target: WebUiTransportTarget,
  key: string,
  body: string,
  requestId: string,
  mode?: 'auto' | 'turn' | 'steer',
) {
  const requestHeaders = headers(target);
  requestHeaders.set('Content-Type', 'application/json');
  const payload: Record<string, string> = { body, requestId };
  if (mode) payload.mode = mode;
  const result = await requestPluginControlJson<SendProtocolResult>(
    `${targetEndpoint(key)}/send`,
    {
      method: 'POST',
      headers: requestHeaders,
      redirect: 'error',
      body: JSON.stringify(payload),
      signal: AbortSignal.timeout(20000),
    },
    target,
  );
  if (!result?.ok || result.targetKey !== key || !result.receipt?.ok || !result.delivery?.id) {
    throw new Error('未收到目标会话的协议签收回执');
  }
  return result;
}

import { useEffect, useState } from 'react';
import { Tag, Tooltip, message } from 'antd';
import Button from '@/components/ui/AppButton';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  LoadingOutlined,
  ReloadOutlined,
  SyncOutlined
} from '@ant-design/icons';
import { formatAgo } from './egress-pool-presentation';
import { netcompatAPI, type WindowsTunStatus } from './netcompat-api';

const STATE_META: Record<string, { label: string; color: string; icon: JSX.Element }> = {
  healthy: { label: 'TUN 正常', color: 'success', icon: <CheckCircleOutlined /> },
  detected: { label: '检测到网络异常', color: 'warning', icon: <ExclamationCircleOutlined /> },
  repairing: { label: '正在自动修复', color: 'processing', icon: <LoadingOutlined /> },
  repaired: { label: '已自动修复', color: 'success', icon: <CheckCircleOutlined /> },
  failed: { label: '修复失败', color: 'error', icon: <CloseCircleOutlined /> },
  unknown: { label: '等待检测', color: 'default', icon: <SyncOutlined /> }
};

/**
 * Windows TUN 兼容守护状态。
 *
 * 只占一行：状态标签、最近检查时间、网卡名和「立即修复」按钮；不使用大块
 * 提示卡或左侧竖条。非 Windows 或未启用守护时整行不渲染。
 */
export function WindowsTunGuardStatus() {
  const [status, setStatus] = useState<WindowsTunStatus | null>(null);
  const [repairing, setRepairing] = useState(false);
  const [now, setNow] = useState(Date.now());

  useEffect(() => {
    let cancelled = false;
    const controller = new AbortController();
    const load = async () => {
      try {
        const next = await netcompatAPI.status(controller.signal);
        if (!cancelled) setStatus(next);
      } catch (_error) {
        // 状态读取失败不打扰用户；下一轮轮询会重试。
      }
    };
    void load();
    const poll = window.setInterval(() => void load(), 30_000);
    const clock = window.setInterval(() => setNow(Date.now()), 1_000);
    return () => {
      cancelled = true;
      controller.abort();
      window.clearInterval(poll);
      window.clearInterval(clock);
    };
  }, []);

  if (!status?.supported) return null;

  const meta = STATE_META[status.state] || STATE_META.unknown;
  const checkedAt = status.lastCheckAt || status.updatedAt || 0;
  const checkLabel = checkedAt ? `${formatAgo(checkedAt, now)}检查` : '尚未检查';
  const busy = repairing || status.state === 'repairing';
  // 只有真的需要修复（检测到异常或上次修复失败）才显示修复按钮；
  // 正常/已修复/正在修复时不给多余入口。
  const needsRepair = status.state === 'detected' || status.state === 'failed';
  const lastActionLabel = status.lastActionAt
    ? `${status.lastAction === 'failed' ? '上次修复失败' : '上次修复'} ${formatAgo(status.lastActionAt, now)}`
    : '';

  const repair = async () => {
    setRepairing(true);
    try {
      const next = await netcompatAPI.repair();
      setStatus(next);
      if (next.state === 'repaired' || next.state === 'healthy') {
        message.success(next.message?.trim() || 'TUN 已修复');
      } else {
        message.warning(next.message?.trim() || 'TUN 仍不可用，请稍后重试');
      }
    } catch (error: unknown) {
      message.error((error as Error)?.message?.trim() || '修复失败');
    } finally {
      setRepairing(false);
    }
  };

  return (
    <div className="egress-netcompat" role="status" aria-live="polite">
      <Tag color={meta.color} icon={meta.icon} bordered={false} style={{ marginInlineEnd: 0 }}>
        {meta.label}
      </Tag>
      <span className="egress-netcompat-detail">
        {status.message?.trim() || (status.tunEnabled ? 'Clash TUN 已启用' : 'Clash TUN 未启用')}
      </span>
      {status.interfaceName ? (
        <span className="egress-netcompat-meta">网卡 {status.interfaceName}</span>
      ) : null}
      <Tooltip title={checkedAt ? new Date(checkedAt).toLocaleString() : '尚未检查'}>
        <span className="egress-netcompat-meta">{checkLabel}</span>
      </Tooltip>
      {lastActionLabel ? <span className="egress-netcompat-meta">{lastActionLabel}</span> : null}
      {needsRepair ? (
        <Button
          size="small"
          type="text"
          icon={<ReloadOutlined />}
          loading={busy}
          onClick={() => void repair()}
        >
          {busy ? '正在修复…' : '立即修复'}
        </Button>
      ) : null}
    </div>
  );
}

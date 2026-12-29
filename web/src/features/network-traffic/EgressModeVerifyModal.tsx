import { useState } from 'react';
import { Modal, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { ExperimentOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { networkTrafficAPI } from './network-traffic-api';
import { formatDurationMs, formatSpeed } from './network-traffic-presentation';
import type { VerifyModeEntry, VerifyModesResponse } from './types';

interface EgressModeVerifyModalProps {
  open: boolean;
  onClose: () => void;
}

const STATUS_META: Record<string, { label: string; color: string }> = {
  ok: { label: '已生效', color: 'success' },
  fail_closed: { label: '未启用（fail-closed）', color: 'warning' },
  unavailable: { label: '不可用', color: 'default' },
  error: { label: '异常', color: 'error' }
};

export default function EgressModeVerifyModal({ open, onClose }: EgressModeVerifyModalProps) {
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<VerifyModesResponse | null>(null);
  const [error, setError] = useState('');

  const runVerify = async () => {
    setLoading(true);
    setError('');
    try {
      const data = await networkTrafficAPI.verifyModes();
      setResult(data);
    } catch (err) {
      setError(err instanceof Error ? err.message : '实测失败');
    } finally {
      setLoading(false);
    }
  };

  const columns: ColumnsType<VerifyModeEntry> = [
    {
      title: '出口模式',
      dataIndex: 'label',
      width: 164,
      render: (label: string, row) => (
        <div className="net-traffic-cell-stack">
          <span style={{ whiteSpace: 'normal', wordBreak: 'break-word' }}>{label}</span>
          <span className="net-traffic-cell-sub net-traffic-mono">{row.mode}</span>
        </div>
      )
    },
    {
      title: '结果',
      dataIndex: 'status',
      width: 178,
      render: (status: string) => {
        const meta = STATUS_META[status] || { label: status, color: 'default' };
        return <Tag color={meta.color} style={{ margin: 0, whiteSpace: 'nowrap' }}>{meta.label}</Tag>;
      }
    },
    {
      title: '实测路径与出口',
      key: 'route',
      render: (_value, row) => (
        <div className="net-traffic-cell-stack">
          <span style={{ whiteSpace: 'normal', wordBreak: 'break-word' }}>{row.route || row.proxyUsed || '—'}</span>
          {row.exitIp ? (
            <span className="net-traffic-cell-sub net-traffic-mono">
              出口 {row.exitIp}{row.region ? ` · ${row.region}` : ''}
            </span>
          ) : null}
          <span className="net-traffic-verify-detail">{row.detail}</span>
          {row.caveat ? (
            <Typography.Text type="warning" style={{ fontSize: 11, whiteSpace: 'normal', wordBreak: 'break-word' }}>{row.caveat}</Typography.Text>
          ) : null}
        </div>
      )
    },
    {
      title: '延迟 / 速度',
      key: 'perf',
      width: 104,
      align: 'right',
      render: (_value, row) => (
        <div className="net-traffic-cell-stack" style={{ alignItems: 'flex-end' }}>
          <span className="net-traffic-mono">{row.latencyMs > 0 ? formatDurationMs(row.latencyMs) : '—'}</span>
          <span className="net-traffic-cell-sub net-traffic-mono">{row.speedBps > 0 ? formatSpeed(row.speedBps) : '—'}</span>
        </div>
      )
    }
  ];

  return (
    <Modal
      open={open}
      title="实测 5 种账号出口模式"
      onCancel={onClose}
      width="min(880px, 94vw)"
      footer={[
        <Button key="close" onClick={onClose}>关闭</Button>,
        <Button key="run" type="primary" icon={<ExperimentOutlined />} loading={loading} onClick={() => void runVerify()}>
          {result ? '重新实测' : '开始实测'}
        </Button>
      ]}
    >
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
        使用临时本机 Mock 目标与 Mock 代理以及只读宿主网络探测逐项核验，不会修改任何账号绑定，也不会中断运行中的会话。
      </Typography.Paragraph>
      {error ? (
        <Typography.Paragraph type="danger" style={{ fontSize: 12 }}>{error}</Typography.Paragraph>
      ) : null}
      <Table<VerifyModeEntry>
        size="small"
        rowKey="mode"
        loading={loading}
        pagination={false}
        tableLayout="fixed"
        columns={columns}
        dataSource={result?.modes || []}
        locale={{ emptyText: '点击「开始实测」核验出口池、外部代理（Mock）、系统代理、外部 TUN 与直连' }}
      />
    </Modal>
  );
}

import './DatabaseBackupSection.css';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Button, Card, Input, InputNumber, Modal, Popconfirm, Space, Spin, Switch, Table, Tag, Tooltip, Typography, message
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  DatabaseOutlined,
  DeleteOutlined,
  ReloadOutlined,
  RollbackOutlined,
  SafetyCertificateOutlined,
  SaveOutlined,
  StopOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import {
  databaseBackupAPI,
  type DatabaseBackupJob,
  type DatabaseBackupManifest,
  type DatabaseBackupOverview,
  type DatabaseBackupSettings,
  type DatabaseMonitorSettings,
  type DatabaseMonitorPoint,
  type DatabaseMonitorEvent
} from './database-backup-api';

function formatMB(bytes: number): string {
  if (!bytes) return '0 MB';
  if (bytes >= 1024 * 1024 * 1024) return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GB';
  return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
}

function formatTime(value?: string): string {
  if (!value) return '-';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  const pad = (n: number) => String(n).padStart(2, '0');
  return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate()) + ' ' +
    pad(date.getHours()) + ':' + pad(date.getMinutes()) + ':' + pad(date.getSeconds());
}

function sourceLabel(source: string): { text: string; color: string } {
  switch (source) {
    case 'auto': return { text: '自动', color: 'blue' };
    case 'manual': return { text: '手动', color: 'green' };
    case 'manual-cli': return { text: 'CLI 手动', color: 'green' };
    case 'pre-restore': return { text: '恢复前保护', color: 'purple' };
    default: return { text: source || '未知', color: 'default' };
  }
}

function healthTag(health?: DatabaseBackupOverview['health']) {
  const state = health?.state || 'unknown';
  if (state === 'ok') return <Tag color="green">健康正常</Tag>;
  if (state === 'corrupt') return <Tag color="red">检测到损坏</Tag>;
  if (state === 'error') return <Tag color="orange">检查未完成</Tag>;
  return <Tag>待检查</Tag>;
}

function monitorLevelTag(level?: string) {
  if (level === 'critical') return <Tag className="db-monitor-pill" color="red">异常告警</Tag>;
  if (level === 'warn') return <Tag className="db-monitor-pill" color="orange">注意</Tag>;
  return <Tag className="db-monitor-pill" color="green">监控正常</Tag>;
}

function monitorEventKindLabel(kind: string): string {
  switch (kind) {
    case 'io522': return 'I/O 错误(522)';
    case 'notadb26': return '非数据库(26)';
    case 'corrupt11': return '数据损坏(11)';
    case 'lock_busy': return '锁等待';
    case 'probe_timeout': return '点查超时';
    default: return kind || '其他';
  }
}

function Sparkline({ points, pick, color }: { points: DatabaseMonitorPoint[]; pick: (p: DatabaseMonitorPoint) => number; color: string }) {
  const vals = (points || []).slice(-60).map(pick);
  if (vals.length < 2) {
    return <svg className="db-sparkline" viewBox="0 0 120 26" aria-hidden="true" />;
  }
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const span = max - min || 1;
  const coords = vals.map((v, i) => {
    const x = (i / (vals.length - 1)) * 116 + 2;
    const y = 23 - ((v - min) / span) * 20;
    return x.toFixed(1) + ',' + y.toFixed(1);
  }).join(' ');
  return (
    <svg className="db-sparkline" viewBox="0 0 120 26" aria-hidden="true">
      <polyline fill="none" stroke={color} strokeWidth="1.8" strokeLinejoin="round" strokeLinecap="round" points={coords} />
    </svg>
  );
}

const jobKindText = (job?: DatabaseBackupJob | null): string => {
  if (!job) return '';
  switch (job.kind) {
    case 'create': return '创建数据库备份';
    case 'verify': return '校验数据库备份';
    case 'restore-stage': return '准备恢复副本（解压并完整校验）';
    case 'health-check': return '执行数据库健康检查';
    default: return '备份任务';
  }
};

export default function DatabaseBackupSection() {
  const [overview, setOverview] = useState<DatabaseBackupOverview | null>(null);
  const [initialLoading, setInitialLoading] = useState(true);
  const [note, setNote] = useState('');
  const [savingSettings, setSavingSettings] = useState(false);
  const [draftSettings, setDraftSettings] = useState<DatabaseBackupSettings | null>(null);
  const [draftMonitor, setDraftMonitor] = useState<DatabaseMonitorSettings | null>(null);
  const [savingMonitor, setSavingMonitor] = useState(false);
  const [probing, setProbing] = useState(false);
  const [streamConnected, setStreamConnected] = useState(false);
  const monitor = overview?.monitor;
  const [restoreFlow, setRestoreFlow] = useState<'idle' | 'staging' | 'restarting' | 'waiting-ready'>('idle');
  const trackedJobRef = useRef<string>('');
  const handledJobsRef = useRef<Set<string>>(new Set());
  const restoreFlowRef = useRef(restoreFlow);
  restoreFlowRef.current = restoreFlow;
  const restoreBusyRef = useRef(false);

  const loadOverview = useCallback(async (silent = true) => {
    try {
      const next = await databaseBackupAPI.overview();
      setOverview(next);
    } catch (error) {
      if (!silent) {
        message.error((error as Error)?.message || '读取备份信息失败');
      }
    } finally {
      setInitialLoading(false);
    }
  }, []);

  // 数据刷新只走挂载、窗口聚焦/可见、手动刷新与 SSE 推送，禁止 setInterval 轮询 API。
  useEffect(() => {
    void loadOverview(false);
    const es = databaseBackupAPI.watch();
    es.onopen = () => setStreamConnected(true);
    es.onmessage = (event: MessageEvent) => {
      try {
        const msg = JSON.parse(String(event.data));
        if (msg && msg.type === 'overview' && msg.overview) {
          setOverview(msg.overview as DatabaseBackupOverview);
        }
      } catch {
        // 忽略非 JSON 帧
      }
    };
    es.onerror = () => setStreamConnected(false);
    const onFocus = () => { void loadOverview(true); };
    const onVisible = () => { if (document.visibilityState === 'visible') void loadOverview(true); };
    window.addEventListener('focus', onFocus);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      es.close();
      window.removeEventListener('focus', onFocus);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [loadOverview]);

  const monitorSettingsKey = JSON.stringify(monitor?.settings || null);
  useEffect(() => {
    if (monitor?.settings) setDraftMonitor({ ...monitor.settings });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [monitorSettingsKey]);

  const settingsKey = JSON.stringify(overview?.settings || null);
  useEffect(() => {
    if (overview?.settings) setDraftSettings({ ...overview.settings });
    // 仅在服务端策略值实际变化时同步草稿，避免轮询覆盖正在编辑的表单。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [settingsKey]);

  const beginRestartAndWait = useCallback(async () => {
    if (restoreBusyRef.current) return;
    restoreBusyRef.current = true;
    setRestoreFlow('restarting');
    try {
      await databaseBackupAPI.restartServer();
      setRestoreFlow('waiting-ready');
      const deadline = Date.now() + 120_000;
      let restoredOK = false;
      while (Date.now() < deadline) {
        await new Promise((resolve) => window.setTimeout(resolve, 2500));
        try {
          const next = await databaseBackupAPI.overview();
          setOverview(next);
          if (next.ok && !next.pendingRestore) {
            restoredOK = true;
            break;
          }
        } catch {
          // 重启窗口内请求失败属于正常情况，继续等待服务恢复。
        }
      }
      if (restoredOK) {
        message.success('数据库已恢复，aih-server 已在新库上就绪');
      } else {
        message.warning('服务重启时间较长，请稍后刷新确认恢复结果');
      }
    } catch (error) {
      message.error('触发服务重启失败：' + ((error as Error)?.message || '未知错误'));
    } finally {
      restoreBusyRef.current = false;
      setRestoreFlow('idle');
      void loadOverview(true);
    }
  }, [loadOverview]);

  // 后台任务收尾：任务从 running 变为消失时读取 lastJob 展示结果。
  useEffect(() => {
    const active = overview?.activeJob;
    if (active && active.state === 'running') {
      trackedJobRef.current = active.id;
      return;
    }
    const last = overview?.lastJob;
    if (!last || !trackedJobRef.current || last.id !== trackedJobRef.current) return;
    if (handledJobsRef.current.has(last.id)) return;
    handledJobsRef.current.add(last.id);
    trackedJobRef.current = '';

    if (last.kind === 'restore-stage' && restoreFlowRef.current === 'staging') {
      if (last.state === 'done') {
        void beginRestartAndWait();
      } else {
        setRestoreFlow('idle');
        message.error(last.message || '恢复副本准备失败，原库未受影响');
      }
      return;
    }
    if (last.state === 'done') {
      message.success(last.message || '操作完成');
    } else {
      message.error(last.message || '操作失败');
    }
    void loadOverview(true);
  }, [overview, beginRestartAndWait, loadOverview]);

  const startJob = async (fn: () => Promise<{ ok: boolean; job: DatabaseBackupJob }>) => {
    try {
      const res = await fn();
      if (res.job) {
        trackedJobRef.current = res.job.id;
        handledJobsRef.current.delete(res.job.id);
      }
      void loadOverview(true);
    } catch (error) {
      message.error((error as Error)?.message || '启动任务失败');
    }
  };

  const confirmRestore = (record: DatabaseBackupManifest) => {
    Modal.confirm({
      title: '恢复数据库到此备份？',
      content: '将恢复备份「' + record.id + '」（' + formatTime(record.createdAt) + '）。流程：先解压并完整校验 -> 重启 aih-server -> 在开库前自动替换并清除旧 WAL。原库会先自动做一次压缩安全备份。确认后服务会短暂重启。',
      okText: '恢复并重启服务',
      cancelText: '取消',
      okButtonProps: { danger: true },
      onOk: async () => {
        setRestoreFlow('staging');
        try {
          const res = await databaseBackupAPI.stageRestore(record.id);
          if (res.job) {
            trackedJobRef.current = res.job.id;
            handledJobsRef.current.delete(res.job.id);
          }
          void loadOverview(true);
        } catch (error) {
          setRestoreFlow('idle');
          message.error('启动恢复失败：' + ((error as Error)?.message || '未知错误'));
          throw error;
        }
      }
    });
  };

  const handleSaveSettings = async () => {
    if (!draftSettings) return;
    setSavingSettings(true);
    try {
      const res = await databaseBackupAPI.saveSettings(draftSettings);
      if (res.settings) setDraftSettings({ ...res.settings });
      message.success('自动备份与保留策略已保存');
      void loadOverview(true);
    } catch (error) {
      message.error('保存设置失败：' + ((error as Error)?.message || '未知错误'));
    } finally {
      setSavingSettings(false);
    }
  };

  const handleProbeNow = async () => {
    setProbing(true);
    try {
      const res = await databaseBackupAPI.probe();
      if (res.monitor) {
        setOverview((prev) => prev ? { ...prev, monitor: res.monitor } : prev);
        if (res.monitor.level === 'critical') {
          message.warning('探测完成：发现数据库异常，请查看下方事件详情');
        } else {
          message.success('实时点查完成（' + res.monitor.probeMs + ' ms）');
        }
      }
    } catch (error) {
      message.error('实时探测失败：' + ((error as Error)?.message || '未知错误'));
    } finally {
      setProbing(false);
    }
  };

  const handleSaveMonitorSettings = async () => {
    if (!draftMonitor) return;
    setSavingMonitor(true);
    try {
      const res = await databaseBackupAPI.saveMonitorSettings(draftMonitor);
      if (res.monitorSettings) setDraftMonitor({ ...res.monitorSettings });
      message.success('持续监控设置已保存并立即生效');
    } catch (error) {
      message.error('保存监控设置失败：' + ((error as Error)?.message || '未知错误'));
    } finally {
      setSavingMonitor(false);
    }
  };

  const points = monitor?.points || [];
  const window5 = monitor?.window5m;
  const window1 = monitor?.window1h;

  const activeJob = overview?.activeJob;
  const isJobRunning = Boolean(activeJob && activeJob.state === 'running');
  const isRestoreFlowBusy = restoreFlow !== 'idle';
  const actionsDisabled = isJobRunning || isRestoreFlowBusy;

  const columns: ColumnsType<DatabaseBackupManifest> = [
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      width: 170,
      render: (value: string, row) => (
        <div>
          <div>{formatTime(value)}</div>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>{row.id}</Typography.Text>
        </div>
      )
    },
    {
      title: '来源',
      dataIndex: 'source',
      width: 110,
      render: (source: string) => {
        const meta = sourceLabel(source);
        return <Tag color={meta.color}>{meta.text}</Tag>;
      }
    },
    {
      title: '大小（压缩 / 原始）',
      key: 'size',
      width: 200,
      render: (_: unknown, row) => {
        const ratio = row.size > 0 ? Math.round((row.compressedSize / row.size) * 100) : 0;
        return (
          <span>
            {formatMB(row.compressedSize)} <Typography.Text type="secondary">/ {formatMB(row.size)}</Typography.Text>
            <Tag style={{ marginLeft: 8 }}>{ratio}%</Tag>
          </span>
        );
      }
    },
    {
      title: '完整性',
      dataIndex: 'verifyState',
      width: 130,
      render: (state: string, row) => (
        <Tooltip title={'SHA-256: ' + row.sha256.slice(0, 16) + '... · 最近校验 ' + formatTime(row.lastVerifiedAt)}>
          {state === 'verified' ? <Tag color="green">已通过</Tag> : <Tag color="red">未通过</Tag>}
        </Tooltip>
      )
    },
    {
      title: '备注',
      dataIndex: 'note',
      ellipsis: true,
      render: (value?: string) => value || <Typography.Text type="secondary">-</Typography.Text>
    },
    {
      title: '操作',
      key: 'actions',
      width: 250,
      render: (_: unknown, row) => (
        <Space size={4} wrap>
          <Button
            type="link"
            size="small"
            icon={<SafetyCertificateOutlined />}
            disabled={actionsDisabled}
            onClick={() => void startJob(() => databaseBackupAPI.verify(row.id))}
          >
            验证
          </Button>
          <Button
            type="link"
            size="small"
            icon={<RollbackOutlined />}
            disabled={actionsDisabled}
            onClick={() => confirmRestore(row)}
          >
            恢复
          </Button>
          <Popconfirm
            title="删除该备份？"
            description={'将删除备份文件 ' + row.id}
            okText="删除"
            cancelText="取消"
            okButtonProps={{ danger: true }}
            onConfirm={async () => {
              try {
                await databaseBackupAPI.deleteBackup(row.id);
                message.success('备份已删除');
                void loadOverview(true);
              } catch (error) {
                message.error((error as Error)?.message || '删除失败');
              }
            }}
          >
            <Button type="link" size="small" danger icon={<DeleteOutlined />}>删除</Button>
          </Popconfirm>
        </Space>
      )
    }
  ];

  return (
    <div className="db-backup-section">
      <Card
        title={<Space><DatabaseOutlined /><span>本地数据库备份</span></Space>}
        extra={(
          <Space wrap>
            <Input
              allowClear
              size="middle"
              placeholder="备注（可选）"
              style={{ width: 160 }}
              value={note}
              onChange={(event) => setNote(event.target.value)}
              disabled={actionsDisabled}
            />
            <Button
              type="primary"
              icon={<DatabaseOutlined />}
              disabled={actionsDisabled}
              loading={isJobRunning && activeJob?.kind === 'create'}
              onClick={() => void startJob(() => databaseBackupAPI.create(note))}
            >
              立即备份
            </Button>
            <Button
              icon={<CheckCircleOutlined />}
              disabled={actionsDisabled}
              onClick={() => void startJob(() => databaseBackupAPI.healthCheck())}
            >
              检查数据库
            </Button>
            <Button icon={<ReloadOutlined />} onClick={() => void loadOverview(false)}>刷新</Button>
          </Space>
        )}
      >
        <div className="db-backup-stats">
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">数据库完整性状态</div>
            <div className="db-backup-stat-value">{healthTag(overview?.health)}</div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">
                {overview?.health?.message || '启动后自动执行 quick_check'}
                {overview?.health?.checkedAt ? ' · ' + formatTime(overview.health.checkedAt) : ''}
              </Typography.Text>
            </div>
          </div>
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">当前数据库大小</div>
            <div className="db-backup-stat-value">{overview ? formatMB(overview.dbSize) : '-'}</div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">WAL {overview ? formatMB(overview.dbWalSize) : '-'}</Typography.Text>
            </div>
          </div>
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">受管备份占用</div>
            <div className="db-backup-stat-value">{overview?.backups?.length || 0} 份 · {overview ? formatMB(overview.totalCompressedBytes) : '-'}</div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">超出保留份数的旧备份自动清理</Typography.Text>
            </div>
          </div>
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">磁盘可用空间</div>
            <div className="db-backup-stat-value">{overview ? (overview.freeBytes / (1024 ** 3)).toFixed(1) + ' GB' : '-'}</div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">低于保护阈值时自动暂停新备份</Typography.Text>
            </div>
          </div>
        </div>

        <Typography.Text type="secondary" className="db-backup-inline-note">
          所有备份统一保存在唯一受管目录，不在其它位置散落快照或 WAL 副本：
        </Typography.Text>
        <div style={{ marginTop: 4 }}>
          <Typography.Text code copyable={overview?.directory ? { text: overview.directory } : false} style={{ fontSize: 12 }}>
            {overview?.directory || '-'}
          </Typography.Text>
        </div>

        {isJobRunning && (
          <div className="db-backup-status-line">
            <Spin size="small" />
            <span>{jobKindText(activeJob)}</span>
            {activeJob?.stage ? <Tag>{activeJob.stage}</Tag> : null}
          </div>
        )}
        {restoreFlow !== 'idle' && (
          <div className="db-backup-status-line">
            <Spin size="small" />
            <span>
              {restoreFlow === 'staging' && '正在准备恢复副本（解压与完整性校验），原库尚未改动…'}
              {restoreFlow === 'restarting' && '正在重启 aih-server，启动时自动应用已校验的数据库…'}
              {restoreFlow === 'waiting-ready' && '正在等待 aih-server 在新库上就绪…'}
            </span>
          </div>
        )}
        {overview?.pendingRestore && restoreFlow === 'idle' && (
          <div className="db-backup-status-line">
            <Tag color="orange">待重启应用</Tag>
            <span className="db-backup-inline-note">
              备份 <Typography.Text code>{overview.pendingRestore.id}</Typography.Text> 已校验暂存，重启服务后自动生效
            </span>
            <Button size="small" type="primary" icon={<RollbackOutlined />} onClick={() => { void beginRestartAndWait(); }}>
              立即重启应用
            </Button>
            <Popconfirm
              title="取消本次待执行的恢复？"
              okText="取消恢复"
              cancelText="保留"
              onConfirm={async () => {
                try {
                  await databaseBackupAPI.cancelRestore();
                  message.success('已取消待执行的恢复');
                  void loadOverview(true);
                } catch (error) {
                  message.error((error as Error)?.message || '取消失败');
                }
              }}
            >
              <Button size="small" icon={<StopOutlined />}>取消</Button>
            </Popconfirm>
          </div>
        )}
      </Card>

      <Card
        title={(
          <Space wrap>
            <SafetyCertificateOutlined />
            <span>数据库持续健康监控</span>
            {monitorLevelTag(monitor?.level)}
          </Space>
        )}
        extra={(
          <Space wrap>
            <Button icon={<ThunderboltOutlined />} loading={probing} onClick={() => void handleProbeNow()}>
              立即探测
            </Button>
            <Button
              icon={<CheckCircleOutlined />}
              disabled={actionsDisabled}
              onClick={() => void startJob(() => databaseBackupAPI.healthCheck())}
            >
              深度自检
            </Button>
            <Button icon={<ReloadOutlined />} onClick={() => void loadOverview(false)}>刷新</Button>
          </Space>
        )}
      >
        <div className="db-backup-status-line" style={{ marginTop: 0, marginBottom: 12 }}>
          <Tag className="db-monitor-pill" color={streamConnected ? 'green' : 'orange'}>
            {streamConnected ? 'SSE 实时推送中' : 'SSE 重连中（当前显示最近快照）'}
          </Tag>
          <Tag className="db-monitor-pill">{monitor?.running ? '后台持续采集运行中' : '后台采集未启动（显示最近持久化快照）'}</Tag>
          <Tag className="db-monitor-pill">{monitor?.enabled ? '已启用' : '已暂停探测'}</Tag>
          <Typography.Text type="secondary" className="db-backup-inline-note">
            {monitor?.reason || '正在加载监控指标…'}
          </Typography.Text>
        </div>

        <div className="db-backup-stats">
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">点查延迟（app_kv + codex_reset_auto）</div>
            <div className="db-backup-stat-value">
              {monitor ? String(monitor.probeMs) + ' ms' : '-'}
              <span className="db-sparkline-wrap">
                <Sparkline points={points} pick={(p) => p.probeMs} color={monitor?.probeOk ? '#1677ff' : '#ff4d4f'} />
              </span>
            </div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">
                点查{monitor?.probeOk ? '正常' : '未通过/超时'} · 最近采样 {formatTime(monitor?.lastSampleAt)} · 采样间隔 {monitor?.settings?.sampleIntervalSeconds ?? 15}s
              </Typography.Text>
            </div>
          </div>
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">近 5 分钟异常增量</div>
            <div className="db-backup-stat-value">
              {(window5 ? window5.io522 + window5.notDb26 + window5.corrupt11 : 0) === 0 ? (
                <Tag className="db-monitor-pill" color="green">0（I/O / 非DB / 损坏均无）</Tag>
              ) : (
                <Tag className="db-monitor-pill" color="red">
                  合计 {window5 ? window5.io522 + window5.notDb26 + window5.corrupt11 : 0} 次
                </Tag>
              )}
            </div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">
                近5m：522={window5?.io522 ?? 0} · 26={window5?.notDb26 ?? 0} · 11={window5?.corrupt11 ?? 0} · 锁={window5?.lockBusy ?? 0}
              </Typography.Text>
              <br />
              <Typography.Text type="secondary">
                近1h：522={window1?.io522 ?? 0} · 26={window1?.notDb26 ?? 0} · 11={window1?.corrupt11 ?? 0} · 锁={window1?.lockBusy ?? 0}
              </Typography.Text>
            </div>
          </div>
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">WAL 大小与体积趋势</div>
            <div className="db-backup-stat-value">
              {monitor ? formatMB(monitor.walSize) : '-'}
              <span className="db-sparkline-wrap">
                <Sparkline points={points} pick={(p) => p.walBytes} color="#722ed1" />
              </span>
            </div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">
                库大小 {monitor ? formatMB(monitor.dbSize) : '-'} · 磁盘可用 {monitor ? (monitor.freeBytes / (1024 ** 3)).toFixed(1) + ' GB' : '-'}
              </Typography.Text>
            </div>
          </div>
          <div className="db-backup-stat">
            <div className="db-backup-stat-label">全量完整性自检（quick_check）</div>
            <div className="db-backup-stat-value">{healthTag(monitor?.lastDeepCheck)}</div>
            <div className="db-backup-inline-note">
              <Typography.Text type="secondary">
                上次 {formatTime(monitor?.lastDeepCheck?.checkedAt)} · 耗时 {monitor?.lastDeepCheck?.durationMs ?? 0} ms
              </Typography.Text>
              <br />
              <Typography.Text type="secondary">
                下次预计 {monitor?.nextDeepCheckAt ? formatTime(monitor.nextDeepCheckAt) : '按配置到期自动执行'}
              </Typography.Text>
            </div>
          </div>
        </div>

        <Typography.Text type="secondary" className="db-backup-inline-note">
          累计异常计数：I/O 522 = {monitor?.totals?.io522 ?? 0} · 非数据库 26 = {monitor?.totals?.notDb26 ?? 0} · 损坏 11 = {monitor?.totals?.corrupt11 ?? 0} · 锁等待 = {monitor?.totals?.lockBusy ?? 0} · 点查超时 = {monitor?.totals?.probeTimeout ?? 0}（同类事件 5 分钟内合并计数展示）
        </Typography.Text>

        <div style={{ marginTop: 12 }}>
          <Table
            size="small"
            rowKey="id"
            dataSource={(monitor?.events || []).slice(0, 10) as DatabaseMonitorEvent[]}
            pagination={false}
            scroll={{ x: 720 }}
            locale={{ emptyText: '监控期间未捕获到数据库 I/O、非数据库、损坏或锁异常事件' }}
            columns={[
              {
                title: '级别',
                dataIndex: 'level',
                width: 90,
                render: (v: string) => v === 'critical' ? <Tag className="db-monitor-pill" color="red">严重</Tag> : <Tag className="db-monitor-pill" color="orange">警告</Tag>
              },
              {
                title: '类型',
                dataIndex: 'kind',
                width: 130,
                render: (v: string) => monitorEventKindLabel(v)
              },
              {
                title: '次数',
                dataIndex: 'count',
                width: 80,
                render: (v: number) => <Tag className="db-monitor-pill">{v}</Tag>
              },
              {
                title: '最近时间',
                dataIndex: 'lastAt',
                width: 170,
                render: (v: string) => formatTime(v)
              },
              {
                title: '摘要',
                dataIndex: 'message',
                render: (v: string) => <Typography.Text ellipsis={{ tooltip: v }} style={{ maxWidth: 480, fontSize: 12 }}>{v}</Typography.Text>
              }
            ]}
          />
        </div>

        <div className="db-monitor-settings">
          <div className="db-backup-settings-bar">
            <div className="db-backup-settings-item">
              <Switch
                checked={draftMonitor?.enabled ?? true}
                onChange={(checked) => setDraftMonitor((prev) => prev ? { ...prev, enabled: checked } : prev)}
              />
              <span>启用持续监控</span>
            </div>
            <div className="db-backup-settings-item">
              <span>采样间隔</span>
              <InputNumber
                min={5}
                max={300}
                step={5}
                value={draftMonitor?.sampleIntervalSeconds ?? 15}
                onChange={(value) => setDraftMonitor((prev) => prev ? { ...prev, sampleIntervalSeconds: Number(value) || 15 } : prev)}
              />
              <span>秒</span>
            </div>
            <div className="db-backup-settings-item">
              <span>深度自检间隔</span>
              <InputNumber
                min={30}
                max={10080}
                step={30}
                value={draftMonitor?.healthIntervalMinutes ?? 360}
                onChange={(value) => setDraftMonitor((prev) => prev ? { ...prev, healthIntervalMinutes: Number(value) || 360 } : prev)}
              />
              <span>分钟</span>
            </div>
            <div className="db-backup-settings-item">
              <span>WAL 告警阈值</span>
              <InputNumber
                min={32}
                max={32768}
                step={64}
                value={draftMonitor?.walWarnMB ?? 512}
                onChange={(value) => setDraftMonitor((prev) => prev ? { ...prev, walWarnMB: Number(value) || 512 } : prev)}
              />
              <span>MB</span>
            </div>
            <div className="db-backup-settings-item">
              <span>点查延迟告警</span>
              <InputNumber
                min={20}
                max={10000}
                step={50}
                value={draftMonitor?.latencyWarnMs ?? 200}
                onChange={(value) => setDraftMonitor((prev) => prev ? { ...prev, latencyWarnMs: Number(value) || 200 } : prev)}
              />
              <span>ms</span>
            </div>
            <Button type="primary" icon={<SaveOutlined />} loading={savingMonitor} onClick={() => void handleSaveMonitorSettings()}>
              保存监控设置
            </Button>
          </div>
        </div>
      </Card>

      <Card title={<Space><SaveOutlined /><span>自动备份与保留策略</span></Space>}>
        <div className="db-backup-settings-bar">
          <div className="db-backup-settings-item">
            <Switch
              checked={draftSettings?.autoEnabled ?? true}
              onChange={(checked) => setDraftSettings((prev) => prev ? { ...prev, autoEnabled: checked } : prev)}
            />
            <span>启用自动备份</span>
          </div>
          <div className="db-backup-settings-item">
            <span>间隔</span>
            <InputNumber
              min={30}
              max={10080}
              step={30}
              value={draftSettings?.intervalMinutes ?? 360}
              onChange={(value) => setDraftSettings((prev) => prev ? { ...prev, intervalMinutes: Number(value) || 360 } : prev)}
            />
            <span>分钟</span>
          </div>
          <div className="db-backup-settings-item">
            <span>最多保留</span>
            <InputNumber
              min={2}
              max={60}
              value={draftSettings?.maxCount ?? 8}
              onChange={(value) => setDraftSettings((prev) => prev ? { ...prev, maxCount: Number(value) || 8 } : prev)}
            />
            <span>份</span>
          </div>
          <div className="db-backup-settings-item">
            <span>最小剩余磁盘</span>
            <InputNumber
              min={2}
              max={500}
              value={draftSettings?.minFreeGB ?? 8}
              onChange={(value) => setDraftSettings((prev) => prev ? { ...prev, minFreeGB: Number(value) || 8 } : prev)}
            />
            <span>GB</span>
          </div>
          <Button
            type="primary"
            icon={<SaveOutlined />}
            loading={savingSettings}
            onClick={() => void handleSaveSettings()}
          >
            保存设置
          </Button>
        </div>
      </Card>

      <Card
        title={<Space><span>备份列表</span>{overview?.backups?.length ? <Tag>{overview.backups.length}</Tag> : null}</Space>}
        extra={(
          <Popconfirm
            title="清理超出保留份数的旧备份？"
            description={draftSettings ? '按当前保留策略保留最新 ' + draftSettings.maxCount + ' 份' : undefined}
            okText="清理"
            cancelText="取消"
            onConfirm={async () => {
              try {
                const res = await databaseBackupAPI.prune(draftSettings?.maxCount);
                message.success('已清理 ' + (res.removed || 0) + ' 份旧备份');
                void loadOverview(true);
              } catch (error) {
                message.error((error as Error)?.message || '清理失败');
              }
            }}
          >
            <Button size="small" icon={<CloseCircleOutlined />} disabled={!overview?.backups?.length}>清理旧备份</Button>
          </Popconfirm>
        )}
      >
        <Table<DatabaseBackupManifest>
          size="small"
          rowKey="id"
          loading={initialLoading}
          columns={columns}
          dataSource={overview?.backups || []}
          scroll={{ x: 960 }}
          pagination={{ pageSize: 10, hideOnSinglePage: true, showSizeChanger: false }}
          locale={{ emptyText: '暂无受管备份，点击右上角「立即备份」创建第一份压缩备份' }}
        />
      </Card>
    </div>
  );
}

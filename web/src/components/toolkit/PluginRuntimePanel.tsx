import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Drawer,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
  message
} from 'antd';
import {
  FileTextOutlined,
  ReloadOutlined,
  SettingOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import ToolkitPanelHeader from './ToolkitPanelHeader';
import { toolkitAPI } from '@/services/api';
import type {
  PluginRuntimeAction,
  PluginRuntimeConfig,
  PluginRuntimeInstance
} from '@/types';

const STATE_LABEL: Record<string, string> = {
  online: '在线',
  starting: '启动中',
  waiting_auth: '等待授权',
  offline: '离线',
  expired: '已过期',
  not_logged_in: '未登录',
  failed: '失败',
  stopped: '已停止',
  unknown: '未知'
};

function stateColor(state: string): string {
  switch (state) {
    case 'online': return 'success';
    case 'starting': return 'processing';
    case 'waiting_auth': return 'warning';
    case 'failed': return 'error';
    case 'expired': return 'error';
    default: return 'default';
  }
}

function actionType(action: PluginRuntimeAction): 'primary' | 'default' | 'dashed' | 'link' | 'text' {
  if (action.kind === 'primary') return 'primary';
  return 'default';
}

function actionDanger(action: PluginRuntimeAction): boolean {
  return action.kind === 'danger';
}

function buildDefinition(schema: Record<string, unknown> | undefined) {
  const properties = (schema?.properties || {}) as Record<string, Record<string, unknown>>;
  return Object.entries(properties).filter(([, value]) => value && typeof value === 'object');
}

export default function PluginRuntimePanel({ pluginId, embedded = false }: { pluginId?: string; embedded?: boolean }) {
  const [instances, setInstances] = useState<PluginRuntimeInstance[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [settings, setSettings] = useState<PluginRuntimeConfig | null>(null);
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [logs, setLogs] = useState<{ instance?: PluginRuntimeInstance; text: string; path?: string } | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const report = await toolkitAPI.getPluginRuntimeInstances(pluginId);
      setInstances(Array.isArray(report.instances) ? report.instances : []);
      if (report.warnings?.length) setError(report.warnings.join('；'));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : '插件实例读取失败');
    } finally {
      setLoading(false);
    }
  }, [pluginId]);

  useEffect(() => { void load(); }, [load]);

  const openLogs = useCallback(async (instance: PluginRuntimeInstance) => {
    setBusy(`${instance.instanceId}:logs`);
    try {
      const result = await toolkitAPI.getPluginRuntimeLogs({
        contributionId: instance.contributionId,
        instanceId: instance.instanceId,
        lines: 200
      });
      setLogs({
        instance,
        text: (result.logs?.lines || []).join('\n'),
        path: result.logs?.logPath
      });
    } catch (reason) {
      message.error(reason instanceof Error ? reason.message : '日志读取失败');
    } finally {
      setBusy('');
    }
  }, []);

  const runAction = useCallback(async (instance: PluginRuntimeInstance, action: PluginRuntimeAction) => {
    if (action.id === 'logs') {
      await openLogs(instance);
      return;
    }
    const execute = async () => {
      setBusy(`${instance.instanceId}:${action.id}`);
      try {
        const result = await toolkitAPI.operatePluginRuntimeInstance({
          contributionId: instance.contributionId,
          instanceId: instance.instanceId,
          action: action.id,
          confirmed: Boolean(action.confirm)
        });
        if (!result.ok || result.result?.ok === false) {
          message.error(result.result?.message || `${action.label}失败`);
        } else {
          message.success(`${instance.label} · ${action.label}完成`);
        }
        await load();
      } catch (reason) {
        message.error(reason instanceof Error ? reason.message : `${action.label}失败`);
      } finally {
        setBusy('');
      }
    };
    if (action.confirm) {
      Modal.confirm({
        title: `${action.label} ${instance.label}`,
        content: action.id === 'remove'
          ? '将删除该账号的 device.json、MQTT 证书与本地运行目录，不可恢复。'
          : '该操作会断开当前账号的 remote 连接。',
        okText: action.label,
        okButtonProps: { danger: true },
        cancelText: '取消',
        onOk: execute
      });
      return;
    }
    await execute();
  }, [load, openLogs]);

  const openSettings = useCallback(async (instance: PluginRuntimeInstance) => {
    setBusy(`${instance.instanceId}:settings`);
    try {
      const result = await toolkitAPI.getPluginRuntimeConfig(instance.pluginId, instance.instanceId);
      setSettings(result.config);
    } catch (reason) {
      message.error(reason instanceof Error ? reason.message : '配置读取失败');
    } finally {
      setBusy('');
    }
  }, []);

  const saveSettings = useCallback(async () => {
    if (!settings) return;
    setSettingsBusy(true);
    try {
      await toolkitAPI.savePluginInstanceConfig({
        pluginId: settings.pluginId,
        instanceId: settings.instanceId,
        version: settings.version,
        configuration: settings.configuration
      });
      message.success('配置已保存');
      setSettings(null);
      await load();
    } catch (reason) {
      message.error(reason instanceof Error ? reason.message : '配置保存失败');
    } finally {
      setSettingsBusy(false);
    }
  }, [load, settings]);

  const columns = useMemo(() => [
    {
      title: '插件',
      dataIndex: 'pluginId',
      width: 190,
      render: (value: string) => <Typography.Text code>{value}</Typography.Text>
    },
    {
      title: '账号 / 实例',
      key: 'instance',
      render: (_: unknown, instance: PluginRuntimeInstance) => (
        <Space direction="vertical" size={0}>
          <Typography.Text strong>{instance.label || instance.instanceId}</Typography.Text>
          <Typography.Text type="secondary">{instance.instanceId}</Typography.Text>
        </Space>
      )
    },
    {
      title: '状态',
      dataIndex: 'state',
      width: 110,
      render: (state: string, instance: PluginRuntimeInstance) => (
        <Space size={4}>
          <Tag color={stateColor(state)}>{STATE_LABEL[state] || state}</Tag>
          {instance.online ? <Tag color="green">online</Tag> : null}
        </Space>
      )
    },
    {
      title: '身份',
      key: 'identity',
      render: (_: unknown, instance: PluginRuntimeInstance) => {
        const identity = instance.identity || {};
        const email = identity.email || '';
        const device = identity.deviceId || '';
        return (
          <Space direction="vertical" size={0}>
            <Typography.Text>{email || '—'}</Typography.Text>
            {device ? <Typography.Text type="secondary">{device.slice(0, 18)}…</Typography.Text> : null}
          </Space>
        );
      }
    },
    {
      title: '操作',
      key: 'actions',
      width: 360,
      render: (_: unknown, instance: PluginRuntimeInstance) => (
        <Space wrap size={6}>
          {(instance.actions || []).map((action) => (
            <Button
              key={action.id}
              size="small"
              type={actionType(action)}
              danger={actionDanger(action)}
              icon={action.id === 'logs' ? <FileTextOutlined /> : undefined}
              disableDebounce={action.id === 'logs'}
              loading={busy === `${instance.instanceId}:${action.id}`}
              onClick={() => void runAction(instance, action)}
            >
              {action.label}
            </Button>
          ))}
          <Button
            size="small"
            icon={<SettingOutlined />}
            loading={busy === `${instance.instanceId}:settings`}
            onClick={() => void openSettings(instance)}
          >
            设置
          </Button>
        </Space>
      )
    }
  ], [busy, openSettings, runAction]);

  const fields = useMemo(() => buildDefinition(settings?.configSchema), [settings]);

  return (
    <section className="toolkit-page toolkit-domain-panel" aria-labelledby="toolkit-plugin-runtime">
      {embedded ? (
        <Space style={{ width: '100%', justifyContent: 'flex-end' }}>
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
            刷新
          </Button>
        </Space>
      ) : (
        <ToolkitPanelHeader
          titleId="toolkit-plugin-runtime"
          title="插件管理"
          subtitle="账号实例与插件设置；动作由插件声明，配置写入走插件实例 CAS。"
          extra={(
            <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
              刷新
            </Button>
          )}
        />
      )}

      {error ? (
        <InlineNote tone="error" description={error} action={<Button size="small" onClick={() => void load()}>重试</Button>}>
          部分插件实例不可用
        </InlineNote>
      ) : null}

      {!loading && !instances.length ? (
        <Empty description="当前没有可管理的插件实例" />
      ) : (
        <Table<PluginRuntimeInstance>
          rowKey={(instance) => `${instance.pluginId}:${instance.instanceId}`}
          loading={loading}
          dataSource={instances}
          columns={columns}
          pagination={false}
          size="middle"
        />
      )}

      <Drawer
        title={logs?.instance ? `${logs.instance.label} · 日志` : '日志'}
        width={720}
        open={Boolean(logs)}
        onClose={() => setLogs(null)}
        destroyOnClose
      >
        {logs?.path ? <Typography.Text type="secondary">{logs.path}</Typography.Text> : null}
        <pre className="plugin-runtime-log">{logs?.text || '暂无日志'}</pre>
      </Drawer>

      <Drawer
        title={settings ? `${settings.pluginId} · 设置` : '设置'}
        width={520}
        open={Boolean(settings)}
        onClose={() => setSettings(null)}
        destroyOnClose
        extra={(
          <Button type="primary" loading={settingsBusy} onClick={() => void saveSettings()}>
            保存
          </Button>
        )}
      >
        {settings ? (
          <Form layout="vertical">
            {fields.length ? fields.map(([key, schema]) => {
              const value = settings.configuration?.[key];
              const description = typeof schema.description === 'string' ? schema.description : '';
              const type = String(schema.type || '');
              const enumValues = Array.isArray(schema.enum) ? schema.enum.map((item) => String(item)) : [];
              return (
                <Form.Item key={key} label={key} help={description || undefined}>
                  {enumValues.length ? (
                    <Select
                      value={value === undefined ? undefined : String(value)}
                      options={enumValues.map((item) => ({ value: item, label: item }))}
                      onChange={(next) => setSettings((current) => current ? {
                        ...current,
                        configuration: { ...current.configuration, [key]: next }
                      } : current)}
                    />
                  ) : type === 'boolean' ? (
                    <Switch
                      checked={Boolean(value)}
                      onChange={(next) => setSettings((current) => current ? {
                        ...current,
                        configuration: { ...current.configuration, [key]: next }
                      } : current)}
                    />
                  ) : type === 'integer' || type === 'number' ? (
                    <InputNumber
                      style={{ width: '100%' }}
                      value={typeof value === 'number' ? value : undefined}
                      min={typeof schema.minimum === 'number' ? schema.minimum : undefined}
                      max={typeof schema.maximum === 'number' ? schema.maximum : undefined}
                      onChange={(next) => setSettings((current) => current ? {
                        ...current,
                        configuration: { ...current.configuration, [key]: next ?? undefined }
                      } : current)}
                    />
                  ) : (
                    <Input
                      value={value === undefined ? '' : String(value)}
                      onChange={(event) => setSettings((current) => current ? {
                        ...current,
                        configuration: { ...current.configuration, [key]: event.target.value }
                      } : current)}
                    />
                  )}
                </Form.Item>
              );
            }) : <Empty description="该插件没有可配置字段" />}
          </Form>
        ) : null}
      </Drawer>
    </section>
  );
}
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
  PlusOutlined,
  ReloadOutlined,
  SettingOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import ToolkitPanelHeader from './ToolkitPanelHeader';
import PluginProcessTree from './PluginProcessTree';
import { toolkitAPI } from '@/services/api';
import { useActiveDeviceScope, useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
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

type RuntimePanelProps = { pluginId?: string; embedded?: boolean };
export default function PluginRuntimePanel(props: RuntimePanelProps) {
  const scope = useActiveDeviceScope();
  return <PluginRuntimeWorkspace key={scope} {...props} />;
}

function PluginRuntimeWorkspace({ pluginId, embedded = false }: RuntimePanelProps) {
  const { target, isCurrent, confirm } = useDeviceOperationScope();
  const [instances, setInstances] = useState<PluginRuntimeInstance[]>([]);
  const [actions, setActions] = useState<PluginRuntimeAction[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [settings, setSettings] = useState<PluginRuntimeConfig | null>(null);
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [logs, setLogs] = useState<{ instance?: PluginRuntimeInstance; text: string; path?: string } | null>(null);
  const [createAction, setCreateAction] = useState<PluginRuntimeAction | null>(null);
  const [createName, setCreateName] = useState('');
  const [verification, setVerification] = useState<{ uri: string; code?: string; label?: string } | null>(null);

  const load = useCallback(async (options?: { silent?: boolean }) => {
    if (!options?.silent) setLoading(true);
    setError('');
    try {
      const report = await toolkitAPI.getPluginRuntimeInstances(pluginId, target);
      setInstances(Array.isArray(report.instances) ? report.instances : []);
      setActions(Array.isArray(report.actions) ? report.actions : []);
      if (report.warnings?.length) setError(report.warnings.join('；'));
    } catch (reason) {
      if (!isCurrent()) return;
      setError(reason instanceof Error ? reason.message : '插件实例读取失败');
    } finally {
      if (!options?.silent) setLoading(false);
    }
  }, [pluginId]);

  useEffect(() => { void load(); }, [load]);

  // Device authorization and managed startup complete outside this request.
  // 禁用 setInterval 轮询：过渡状态期间仅在窗口聚焦或重新可见时静默同步，同时始终保留头部手动刷新。
  useEffect(() => {
    if (!instances.some(item => ['waiting_auth', 'starting'].includes(item.state))) return;
    const onActive = () => { if (!document.hidden && !busy) void load({ silent: true }); };
    document.addEventListener('visibilitychange', onActive);
    window.addEventListener('focus', onActive);
    return () => {
      document.removeEventListener('visibilitychange', onActive);
      window.removeEventListener('focus', onActive);
    };
  }, [instances, busy, load]);

  const openLogs = useCallback(async (instance: PluginRuntimeInstance) => {
    setBusy(`${instance.instanceId}:logs`);
    try {
      const result = await toolkitAPI.getPluginRuntimeLogs({
        contributionId: instance.contributionId,
        instanceId: instance.instanceId,
        lines: 200
      }, target);
      setLogs({
        instance,
        text: (result.logs?.lines || []).join('\n'),
        path: result.logs?.logPath
      });
    } catch (reason) {
      if (!isCurrent()) return;
      message.error(reason instanceof Error ? reason.message : '日志读取失败');
    } finally {
      setBusy('');
    }
  }, []);

  const handleResult = useCallback((label: string, actionLabel: string, result: Awaited<ReturnType<typeof toolkitAPI.operatePluginRuntimeInstance>>) => {
    if (!result.ok || result.result?.ok === false) {
      message.error(result.result?.message || `${actionLabel}失败`);
      return;
    }
    if (result.result?.verificationUri) {
      setVerification({
        uri: result.result.verificationUri,
        code: result.result.userCode,
        label
      });
      return;
    }
    message.success(`${label} · ${actionLabel}完成`);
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
        }, target);
        handleResult(instance.label, action.label, result);
        await load();
      } catch (reason) {
        if (!isCurrent()) return;
        message.error(reason instanceof Error ? reason.message : `${action.label}失败`);
      } finally {
        setBusy('');
      }
    };
    const isDesktopCommander = (pluginId || instance.pluginId) === 'desktop-commander.multi';
    if (action.confirm) {
      confirm({
        title: `${action.label} ${instance.label}`,
        content: action.id === 'remove'
          ? (isDesktopCommander
            ? '将删除该账号的 device.json、MQTT 证书与本地运行目录，不可恢复。'
            : '将删除该实例的本地状态与运行目录，不可恢复。')
          : action.id === 'stop'
            ? '将结束 ' + instance.label + '（pid ' + (instance.identity?.pid || '—') + '）及其子进程。确认继续？'
            : '将执行「' + action.label + '」，可能影响正在运行的实例。确认继续？',
        okText: action.label,
        okButtonProps: { danger: true },
        cancelText: '取消',
        onOk: execute
      });
      return;
    }
    await execute();
  }, [handleResult, load, openLogs]);

  const runGlobalAction = useCallback((action: PluginRuntimeAction) => {
    if (action.id === 'create') {
      setCreateName('');
      setCreateAction(action);
      return;
    }
    confirm({
      title: action.label,
      content: '确认执行该插件动作？',
      okText: action.label,
      cancelText: '取消',
      onOk: async () => {
        setBusy(`global:${action.id}`);
        try {
          const result = await toolkitAPI.operatePluginRuntimeInstance({
            contributionId: action.contributionId || instances[0]?.contributionId || '',
            instanceId: '',
            action: action.id,
            confirmed: Boolean(action.confirm)
          }, target);
          handleResult(pluginId || '实例', action.label, result);
          await load();
        } catch (reason) {
          if (!isCurrent()) return;
          message.error(reason instanceof Error ? reason.message : `${action.label}失败`);
        } finally {
          setBusy('');
        }
      }
    });
  }, [handleResult, instances, load, pluginId]);

  const submitCreate = useCallback(async () => {
    const action = createAction;
    if (!action) return;
    setBusy('global:create');
    try {
      const result = await toolkitAPI.operatePluginRuntimeInstance({
        contributionId: action.contributionId || instances[0]?.contributionId || '',
        instanceId: '',
        action: 'create',
        values: createName.trim() ? { label: createName.trim() } : {}
      }, target);
      if (!result.ok || result.result?.ok === false) {
        message.error(result.result?.message || '添加账号失败');
        return;
      }
      setCreateAction(null);
      const created = result.result?.instance;
      handleResult(created?.label || createName.trim() || '新账号', '添加账号', result);
      await load();
    } catch (reason) {
      if (!isCurrent()) return;
      message.error(reason instanceof Error ? reason.message : '添加账号失败');
    } finally {
      setBusy('');
    }
  }, [createAction, createName, handleResult, instances, load]);

  const openSettings = useCallback(async (instance: PluginRuntimeInstance) => {
    setBusy(`${instance.instanceId}:settings`);
    try {
      const result = await toolkitAPI.getPluginRuntimeConfig(instance.pluginId, instance.pluginId, target);
      setSettings(result.config);
    } catch (reason) {
      if (!isCurrent()) return;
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
      }, target);
      message.success('配置已保存');
      setSettings(null);
      await load();
    } catch (reason) {
      if (!isCurrent()) return;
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
        const verifyUri = identity.verificationUri || '';
        const userCode = identity.userCode || '';
        return (
          <Space direction="vertical" size={0}>
            <Typography.Text>{email || '—'}</Typography.Text>
            {device ? <Typography.Text type="secondary">{device.slice(0, 18)}…</Typography.Text> : null}
            {verifyUri ? (
              <Typography.Link href={verifyUri} target="_blank" rel="noreferrer" style={{ wordBreak: 'break-all' }}>
                {userCode || '等待授权'} · 打开授权页
              </Typography.Link>
            ) : null}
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
              disabled={Boolean(busy)}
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
  // Older Go hosts kept an arbitrary eight identity fields. Only recover a
  // missing view for the built-in process manager's exact summary instance.
  const processTree = useMemo(() => instances.find((item) => item.identity?.view === 'process-tree' || (
    item.identity?.view == null && item.pluginId === 'aih.process-manager'
    && item.contributionId === 'aih.process-manager.instances' && item.instanceId === 'aih-tree'
    && (!item.identity?.contributionId || item.identity.contributionId === 'aih.process-manager.command')
  )), [instances]);

  return (
    <section className="toolkit-page toolkit-domain-panel" aria-labelledby="toolkit-plugin-runtime">
      {embedded ? (
        <Space style={{ width: '100%', justifyContent: 'flex-end' }}>
          {pluginId ? <Button size="small" icon={<SettingOutlined />} disabled={Boolean(busy)} onClick={() => void openSettings({ pluginId } as PluginRuntimeInstance)}>插件设置</Button> : null}
          {actions.map((action) => (
            <Button
              key={action.id}
              size="small"
              type={actionType(action)}
              danger={actionDanger(action)}
              icon={action.id === 'create' ? <PlusOutlined /> : undefined}
              loading={busy === `global:${action.id}`}
              disabled={Boolean(busy)}
              onClick={() => runGlobalAction(action)}
            >
              {action.label}
            </Button>
          ))}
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
            <Space>
              {actions.map((action) => (
                <Button
                  key={action.id}
                  type={actionType(action)}
                  danger={actionDanger(action)}
                  icon={action.id === 'create' ? <PlusOutlined /> : undefined}
                  loading={busy === `global:${action.id}`}
              disabled={Boolean(busy)}
                  onClick={() => runGlobalAction(action)}
                >
                  {action.label}
                </Button>
              ))}
              <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
                刷新
              </Button>
            </Space>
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
      ) : processTree ? (
        <PluginProcessTree
          contributionId={processTree.identity?.contributionId || ''}
          summary={processTree.identity}
        />
      ) : (
        <div className="aih-refresh-surface" data-refreshing={loading && instances.length > 0 ? 'true' : undefined}>
          <Table<PluginRuntimeInstance>
            rowKey={(instance) => `${instance.pluginId}:${instance.instanceId}`}
            loading={loading && instances.length === 0}
            dataSource={instances}
            columns={columns}
            pagination={false}
            size="middle"
          />
        </div>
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

      <Modal
        title={pluginId === 'desktop-commander.multi' ? '添加账号' : (createAction?.label || '新建实例')}
        open={Boolean(createAction)}
        confirmLoading={busy === 'global:create'}
        okText={pluginId === 'desktop-commander.multi' ? '开始登录' : '确定'}
        cancelText="取消"
        onOk={() => void submitCreate()}
        onCancel={() => setCreateAction(null)}
        destroyOnClose
      >
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          <Typography.Text type="secondary">
            {pluginId === 'desktop-commander.multi'
              ? '会新建一个独立账号并启动设备码登录；随后在浏览器完成授权即可上线。'
              : '请输入新实例名称（可留空使用默认名称）。'}
          </Typography.Text>
          <Input
            placeholder={pluginId === 'desktop-commander.multi' ? '账号名称（可选，默认使用登录账号）' : '实例名称（可选）'}
            value={createName}
            maxLength={64}
            onChange={(event) => setCreateName(event.target.value)}
          />
        </Space>
      </Modal>

      <Modal
        title="完成设备授权"
        open={Boolean(verification)}
        okText="我已授权，刷新状态"
        cancelText="稍后"
        onOk={() => { setVerification(null); void load(); }}
        onCancel={() => setVerification(null)}
        destroyOnClose
      >
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          {verification?.label ? <Typography.Text strong>{verification.label}</Typography.Text> : null}
          <Typography.Text>在浏览器打开下面的地址完成授权：</Typography.Text>
          {verification?.uri ? (
            <Typography.Link href={verification.uri} target="_blank" rel="noreferrer" style={{ wordBreak: 'break-all' }}>
              {verification.uri}
            </Typography.Link>
          ) : null}
          {verification?.code ? <Typography.Text code strong>{verification.code}</Typography.Text> : null}
          <Typography.Text type="secondary">
            设备会保持等待授权状态；授权完成后点击下方按钮刷新。
          </Typography.Text>
        </Space>
      </Modal>
    </section>
  );
}

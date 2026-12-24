import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AutoComplete, Card, Empty, Form, Input, message, Popconfirm, Space, Spin, Tooltip } from 'antd';
import { ModalForm } from '@ant-design/pro-components';
import {
  ApiOutlined,
  ArrowDownOutlined,
  ArrowUpOutlined,
  DeleteOutlined,
  EditOutlined,
  MinusCircleOutlined,
  PlusOutlined,
  ReloadOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import { sshConfigAPI } from '@/services/api';
import {
  formatSshProbeTime,
  resolveSshConnectionStatus
} from '@/features/ssh-hosts/ssh-hosts-model';
import type {
  SshConfigHost,
  SshConfigProbeResponse,
  SshConfigSnapshot
} from '@/features/ssh-hosts/ssh-hosts-model';
import '@/components/settings/SshHostCardLists.css';
import './ssh-config-panel.css';

interface HostTestState {
  loading: boolean;
  result?: SshConfigProbeResponse;
  operationError?: string;
  testedAt?: number;
}

type ApiError = {
  response?: { status?: number; data?: { message?: string; error?: string } };
  message?: string;
};

const apiErrorMessage = (err: unknown): string => {
  const error = (err && typeof err === 'object' ? err : {}) as ApiError;
  return error.response?.data?.message || error.response?.data?.error || error.message || '未知错误';
};

const apiErrorStatus = (err: unknown): number | undefined =>
  ((err && typeof err === 'object' ? err : {}) as ApiError).response?.status;

const toPayloadHost = (host: SshConfigHost): SshConfigHost => ({
  id: host.id,
  aliases: host.aliases,
  hostName: host.hostName,
  user: host.user,
  port: host.port,
  identityFiles: host.identityFiles || [],
  proxyJump: host.proxyJump || []
});

const hostKey = (host: SshConfigHost): string => host.id || host.aliases.join(' ');

const hostCanTest = (host: SshConfigHost): boolean => {
  const alias = (host.aliases[0] || '').trim();
  return alias !== '' && !/[*?!]/.test(alias) && alias.toLowerCase() !== 'none';
};

const hostHasProxyCommand = (host: SshConfigHost): boolean =>
  (host.other || []).some((directive) => directive.key.toLowerCase() === 'proxycommand');

const hostTargetText = (host: SshConfigHost): string => {
  const alias = host.aliases[0] || '未命名';
  const targetHost = host.hostName || alias;
  const port = host.port || 22;
  if (!host.hostName && (/[*?!]/.test(alias))) return '通配 / 默认配置段';
  return `${host.user || '当前用户'}@${targetHost}:${port}`;
};

const jumpTokens = (host: SshConfigHost): string[] => {
  const jumps = host.proxyJump || [];
  if (jumps.length === 1 && jumps[0].toLowerCase() === 'none') return [];
  return jumps;
};

const staticChainText = (host: SshConfigHost): string => {
  const target = host.aliases[0] || '目标';
  if (!hostCanTest(host) && !host.hostName) return '默认 / 通配规则段';
  const jumps = jumpTokens(host);
  if (jumps.length === 0) return `本机 → ${target}`;
  return ['本机', ...jumps, target].join(' → ');
};

const identityCompactText = (host: SshConfigHost): string => {
  const files = host.identityFiles || [];
  if (files.length === 0) return 'Agent / 默认私钥';
  const first = files[0];
  return files.length > 1 ? `${first} +${files.length - 1}` : first;
};

const isRuleHost = (host: SshConfigHost): boolean => {
  const alias = (host.aliases[0] || '').trim();
  return !host.hostName && /[*?!]/.test(alias);
};

const resolvedChainText = (response: SshConfigProbeResponse): string => {
  const hops = Array.isArray(response.chain) ? response.chain : [];
  if (hops.length === 0) return '';
  return [
    '本机',
    ...hops.map((hop) => `${hop.alias} [${hop.user || '当前用户'}@${hop.host}:${hop.port}]`)
  ].join(' → ');
};

export default function SshConfigPanel() {
  const [snapshot, setSnapshot] = useState<SshConfigSnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [saving, setSaving] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editingHost, setEditingHost] = useState<SshConfigHost | null>(null);
  const [testStates, setTestStates] = useState<Record<string, HostTestState>>({});
  const [form] = Form.useForm();
  const probes = useRef(new Map<string, symbol>());

  const clearProbeResults = useCallback(() => {
    probes.current.clear();
    setTestStates({});
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const next = await sshConfigAPI.get();
      clearProbeResults();
      setSnapshot(next);
    } catch (err) {
      setLoadError(apiErrorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [clearProbeResults]);

  useEffect(() => {
    void load();
  }, [load]);

  const openHostModal = useCallback((host?: SshConfigHost) => {
    if (host) {
      setEditingHost(host);
      form.setFieldsValue({
        aliases: host.aliases.join(' '),
        hostName: host.hostName || '',
        user: host.user || '',
        port: host.port || 22,
        identityFiles: (host.identityFiles || []).map((value) => ({ value })),
        proxyJump: (host.proxyJump || []).map((value) => ({ value }))
      });
    } else {
      setEditingHost(null);
      form.resetFields();
      form.setFieldsValue({
        aliases: '',
        hostName: '',
        user: '',
        port: 22,
        identityFiles: [],
        proxyJump: []
      });
    }
    setModalOpen(true);
  }, [form]);

  const persistHosts = async (
    hosts: SshConfigHost[],
    successText: string
  ): Promise<boolean> => {
    if (!snapshot) return false;
    setSaving(true);
    try {
      const next = await sshConfigAPI.save({
        revision: snapshot.revision,
        hosts: hosts.map(toPayloadHost)
      });
      clearProbeResults();
      setSnapshot(next);
      message.success(successText);
      return true;
    } catch (err) {
      const status = apiErrorStatus(err);
      message.error(`保存失败: ${apiErrorMessage(err)}`);
      if (status === 409) {
        // 文件被外部改动：刷新修订号与 Host 列表，避免持续拿旧 revision 重试。
        try {
          const fresh = await sshConfigAPI.get();
          setSnapshot(fresh);
        } catch {
          // 保留错误提示；用户可手动刷新。
        }
      }
      return false;
    } finally {
      setSaving(false);
    }
  };

  const handleSaveHost = async (values: Record<string, unknown>): Promise<boolean> => {
    if (!snapshot) return false;
    const aliases = String(values.aliases || '').trim().split(/\s+/).filter(Boolean);
    if (aliases.length === 0) {
      message.error('请输入至少一个 Host 别名');
      return false;
    }
    const identityFiles = ((values.identityFiles as Array<{ value?: string }> | undefined) || [])
      .map((item) => String(item?.value || '').trim())
      .filter(Boolean);
    const proxyJump = ((values.proxyJump as Array<{ value?: string }> | undefined) || [])
      .map((item) => String(item?.value || '').trim())
      .filter(Boolean);
    const port = Number(values.port) || 0;
    const host: SshConfigHost = {
      id: editingHost?.id,
      aliases,
      hostName: String(values.hostName || '').trim(),
      user: String(values.user || '').trim(),
      port,
      identityFiles,
      proxyJump
    };
    const nextHosts = editingHost
      ? snapshot.hosts.map((item) => (item.id === editingHost.id ? { ...host, other: item.other } : item))
      : [...snapshot.hosts, host];
    const saved = await persistHosts(nextHosts, editingHost ? '已更新 Host 配置' : '已添加 Host 配置');
    if (saved) setModalOpen(false);
    return saved;
  };

  const handleDeleteHost = async (host: SshConfigHost) => {
    if (!snapshot) return;
    const nextHosts = snapshot.hosts.filter((item) => item.id !== host.id);
    await persistHosts(nextHosts, '已删除 Host 配置');
  };

  const handleTestHost = async (host: SshConfigHost) => {
    if (!hostCanTest(host)) return;
    const key = hostKey(host);
    const token = Symbol();
    probes.current.set(key, token);
    setTestStates((prev) => ({
      ...prev,
      [key]: { ...prev[key], loading: true, operationError: undefined }
    }));
    try {
      const response = await sshConfigAPI.probe({
        alias: host.aliases[0],
        timeoutMs: 20000
      });
      if (probes.current.get(key) !== token) return;
      setTestStates((prev) => ({
        ...prev,
        [key]: { loading: false, result: response, testedAt: Date.now() }
      }));
    } catch (err) {
      if (probes.current.get(key) !== token) return;
      setTestStates((prev) => ({
        ...prev,
        [key]: { loading: false, operationError: apiErrorMessage(err) }
      }));
    }
  };

  const jumpOptions = useMemo(() => {
    const seen = new Set<string>();
    const options: Array<{ value: string; label: string }> = [];
    for (const host of snapshot?.hosts || []) {
      if (editingHost && host.id === editingHost.id) continue;
      for (const alias of host.aliases) {
        if (!alias || /[*?!]/.test(alias) || seen.has(alias)) continue;
        seen.add(alias);
        options.push({
          value: alias,
          label: host.hostName ? `${alias} · ${host.hostName}` : alias
        });
      }
    }
    return options;
  }, [editingHost, snapshot?.hosts]);

  const watchedJumps = Form.useWatch('proxyJump', form) as Array<{ value?: string }> | undefined;
  const watchedAliases = Form.useWatch('aliases', form) as string | undefined;
  const chainPreview = useMemo(() => {
    const jumps = (watchedJumps || [])
      .map((item) => String(item?.value || '').trim())
      .filter(Boolean);
    const target = String(watchedAliases || '').trim().split(/\s+/).filter(Boolean)[0] || '目标';
    if (jumps.length === 0) return `本机 → ${target}（直连）`;
    if (jumps.length === 1 && jumps[0].toLowerCase() === 'none') {
      return `本机 → ${target}（ProxyJump=none，禁用继承跳板）`;
    }
    return ['本机', ...jumps, target].join(' → ');
  }, [watchedAliases, watchedJumps]);

  if (loading && !snapshot) {
    return <div className="ssh-card-loading"><Spin /></div>;
  }

  if (!snapshot) {
    return (
      <div className="ssh-empty-panel hud-panel hud-panel--sm">
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={loadError ? `读取 SSH 配置失败：${loadError}` : '尚未读到 SSH 配置'}
        />
        <div className="ssh-config-retry">
          <Button size="small" icon={<ReloadOutlined />} onClick={() => void load()}>重试</Button>
        </div>
      </div>
    );
  }

  return (
    <div className="ssh-config-panel">
      <div className="ssh-config-toolbar">
        <div className="ssh-config-toolbar-info">
          <span className={`ssh-config-file-state${snapshot.exists ? ' ssh-config-file-state--ready' : ''}`}>
            <span className="ssh-config-file-dot" aria-hidden />
            {snapshot.exists ? '已存在' : '保存后创建'}
          </span>
          <code className="ssh-config-path" title={snapshot.path}>~/.ssh/config</code>
          <span className="ssh-config-count">{snapshot.hosts.length} 个 Host</span>
          {snapshot.hosts.some((host) => jumpTokens(host).length > 0) ? (
            <span className="ssh-config-count">
              {snapshot.hosts.filter((host) => jumpTokens(host).length > 0).length} 条跳板链
            </span>
          ) : null}
          {snapshot.preservedSections > 0 ? (
            <span className="ssh-config-preserved">保留 {snapshot.preservedSections} 个 Match 段</span>
          ) : null}
        </div>
        <Space size={6} wrap>
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
            刷新
          </Button>
          <Button size="small" type="primary" icon={<PlusOutlined />} onClick={() => openHostModal()}>
            添加 Host
          </Button>
        </Space>
      </div>

      {loadError ? <div className="ssh-config-load-error">刷新失败：{loadError}</div> : null}

      {snapshot.hosts.length === 0 ? (
        <div className="ssh-empty-panel hud-panel hud-panel--sm">
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="~/.ssh/config 中还没有 Host 配置。点击「添加 Host」可视化维护主机与 ProxyJump 跳板链路。"
          />
        </div>
      ) : (
        <div className="ssh-card-list ssh-config-card-list">
          {snapshot.hosts.map((host) => {
            const key = hostKey(host);
            const testState = testStates[key];
            const testing = Boolean(testState?.loading);
            const meta = resolveSshConnectionStatus({
              testing,
              probeStatus: testState?.result?.result.status
            });
            const statusLabel = testState?.operationError ? '探测异常' : meta.label;
            const statusTone = testState?.operationError ? 'error' : meta.tagStatus;
            const probeFailureDetail = testState?.result
              && testState.result.result.status !== 'reachable'
              ? (testState.result.result.stderr
                || (testState.result.result.status === 'auth-required' ? 'SSH 认证未通过' : '网络不可达'))
              : '';
            const jumps = jumpTokens(host);
            const canTest = hostCanTest(host);
            const usesProxyCommand = hostHasProxyCommand(host);
            const showTag = testing || Boolean(testState?.result) || Boolean(testState?.operationError);
            const ruleHost = isRuleHost(host);
            const identityFull = (host.identityFiles || []).length > 0
              ? (host.identityFiles || []).join(', ')
              : 'SSH Agent / 默认私钥';
            const otherDirectives = host.other || [];
            const probeTip = usesProxyCommand
              ? '该 Host 使用 ProxyCommand（原样保留），链路探测只支持直连 / ProxyJump'
              : (canTest ? '按当前 ~/.ssh/config 解析 ProxyJump 链路并真实探测' : '通配符或特殊 Host 不能直接探测');
            const resolvedText = testState?.result ? resolvedChainText(testState.result) : '';
            const failureText = testState?.operationError || probeFailureDetail;

            return (
              <Card
                key={key}
                bordered={false}
                className={`ssh-list-card ssh-config-card hud-panel hud-panel--sm hud-card-lift${ruleHost ? ' ssh-config-card--rule' : ''}`}
              >
                <div className="ssh-config-card-head">
                  <div className="ssh-config-card-identity">
                    {showTag ? (
                      <SettingStatusTag
                        status={statusTone}
                        label={statusLabel}
                        detail={probeFailureDetail || undefined}
                        compact
                      />
                    ) : null}
                    <span className="ssh-config-card-alias" title={host.aliases.join(' ')}>
                      {host.aliases.join(' ') || '未命名 Host'}
                    </span>
                    <code className="ssh-config-card-target" title={hostTargetText(host)}>
                      {hostTargetText(host)}
                    </code>
                    {jumps.length > 0 ? (
                      <span className="ssh-config-mode-pill ssh-config-mode-pill--jump">
                        ProxyJump · {jumps.length} 跳
                      </span>
                    ) : (
                      <span className="ssh-config-mode-pill">{ruleHost ? '规则' : '直连'}</span>
                    )}
                  </div>

                  <div className="ssh-config-card-actions">
                    <Tooltip title={probeTip}>
                      <span className="ssh-config-action-tooltip">
                        <Button
                          size="small"
                          icon={<ApiOutlined />}
                          loading={testing}
                          disabled={!canTest || usesProxyCommand}
                          className="ssh-config-probe-btn"
                          aria-label={`探测 ${host.aliases.join(' ')}`}
                          onClick={() => void handleTestHost(host)}
                        >
                          探测
                        </Button>
                      </span>
                    </Tooltip>
                    <Tooltip title="编辑 Host 配置">
                      <Button
                        size="small"
                        type="text"
                        icon={<EditOutlined />}
                        aria-label="编辑 Host 配置"
                        onClick={() => openHostModal(host)}
                      />
                    </Tooltip>
                    <Popconfirm
                      title={`确认从 ~/.ssh/config 删除 Host ${host.aliases.join(' ')}？`}
                      onConfirm={() => void handleDeleteHost(host)}
                      okText="确认"
                      cancelText="取消"
                      disabled={saving}
                    >
                      <Button
                        size="small"
                        type="text"
                        danger
                        icon={<DeleteOutlined />}
                        disabled={saving}
                        aria-label="删除 Host"
                        title="删除 Host"
                      />
                    </Popconfirm>
                  </div>
                </div>

                <div className="ssh-config-card-meta">
                  <span className="ssh-config-meta-chip ssh-config-meta-chip--chain" title={staticChainText(host)}>
                    <span className="ssh-config-meta-label">链路</span>
                    <span className="ssh-config-chain-text">{staticChainText(host)}</span>
                  </span>
                  <span className="ssh-config-meta-chip" title={identityFull}>
                    <span className="ssh-config-meta-label">身份</span>
                    <span className="ssh-config-meta-value">{identityCompactText(host)}</span>
                  </span>
                  {otherDirectives.length > 0 ? (
                    <Tooltip
                      title={(
                        <div className="ssh-config-other-tooltip">
                          <div className="ssh-config-other-tooltip-title">原样保留的其他参数</div>
                          {otherDirectives.map((directive, index) => (
                            <div className="ssh-config-other-tooltip-row" key={`${directive.key}-${index}`}>
                              <span>{directive.key}</span>
                              <code>{directive.value || '（空）'}</code>
                            </div>
                          ))}
                        </div>
                      )}
                      placement="bottom"
                    >
                      <span className="ssh-config-meta-chip ssh-config-meta-chip--clickable">
                        <span className="ssh-config-meta-label">其他</span>
                        <span className="ssh-config-meta-value">{otherDirectives.length} 项</span>
                      </span>
                    </Tooltip>
                  ) : null}
                  <span className="ssh-config-meta-chip ssh-config-meta-chip--time">
                    <span className="ssh-config-meta-label">探测</span>
                    <span className="ssh-config-meta-value">
                      {testing ? '探测中…' : formatSshProbeTime(testState?.testedAt)}
                    </span>
                  </span>
                </div>

                {resolvedText ? (
                  <div className="ssh-config-card-resolved" title={resolvedText}>
                    <span className="ssh-config-meta-label">解析</span>
                    <span className="ssh-config-chain-text">{resolvedText}</span>
                  </div>
                ) : null}
                {failureText ? (
                  <div className="ssh-config-card-error" title={failureText}>
                    <span className="ssh-config-meta-label">异常</span>
                    <span>{failureText}</span>
                  </div>
                ) : null}
              </Card>
            );
          })}
        </div>
      )}

      <ModalForm
        title={editingHost ? '编辑 Host 配置' : '添加 Host 配置'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        form={form}
        onFinish={handleSaveHost}
        layout="vertical"
        width={680}
        submitter={{
          searchConfig: {
            submitText: saving ? '保存中…' : '保存到 ~/.ssh/config',
            resetText: '取消'
          },
          submitButtonProps: { loading: saving }
        }}
        modalProps={{
          destroyOnClose: true,
          style: { top: 24 },
          styles: { body: { maxHeight: 'calc(100vh - 190px)', overflowY: 'auto' } }
        }}
      >
        <div className="ssh-form-body">
          <Form.Item
            name="aliases"
            label="Host 别名（可多个，用空格分隔）"
            help="例如 B、prod-*；ProxyJump 中填写的跳板名就是这里的别名。"
            rules={[
              { required: true, message: '请输入 Host 别名' },
              {
                validator: async (_, value) => {
                  if (!String(value || '').trim()) throw new Error('请输入 Host 别名');
                }
              }
            ]}
          >
            <Input placeholder="例如：B 或 prod web-*" />
          </Form.Item>

          <div className="ssh-config-target-grid">
            <Form.Item
              name="hostName"
              label="HostName（真实主机名 / IP）"
              help="留空时使用第一个 Host 别名。"
            >
              <Input placeholder="例如：192.168.1.100" />
            </Form.Item>

            <Form.Item
              name="port"
              label="Port"
              rules={[
                { required: true, message: '请输入端口' },
                {
                  validator: async (_, value) => {
                    const port = Number(value);
                    if (!Number.isInteger(port) || port < 1 || port > 65535) {
                      throw new Error('端口必须是 1-65535 的整数');
                    }
                  }
                }
              ]}
            >
              <Input type="number" placeholder="22" min={1} max={65535} />
            </Form.Item>
          </div>

          <Form.Item
            name="user"
            label="User（登录用户名）"
            help="留空时使用当前系统用户。"
          >
            <Input placeholder="例如：ubuntu" />
          </Form.Item>

          <Form.Item
            label="Auth IdentityFile（可选，可多个）"
            tooltip="留空则使用 SSH Agent / 默认私钥；路径必须位于当前主机的 ~/.ssh 内，权限不能对组或其他用户开放。"
          >
            <Form.List name="identityFiles">
              {(fields, { add, remove }) => (
                <div className="ssh-config-list-rows">
                  {fields.map((field) => (
                    <div className="ssh-config-list-row" key={field.key}>
                      <Form.Item {...field} name={[field.name, 'value']} noStyle>
                        <Input placeholder="~/.ssh/id_ed25519_b" />
                      </Form.Item>
                      <Button
                        size="small"
                        icon={<MinusCircleOutlined />}
                        aria-label="移除身份文件"
                        onClick={() => remove(field.name)}
                      />
                    </div>
                  ))}
                  <div>
                    <Button size="small" icon={<PlusOutlined />} onClick={() => add({ value: '' })}>
                      添加 IdentityFile
                    </Button>
                  </div>
                </div>
              )}
            </Form.List>
          </Form.Item>

          <Form.Item
            label="ProxyJump 跳板链（按连接顺序）"
            help="离本机最近的跳板写在最前：B、C 表示 本机 → B → C → 目标；每行一个节点，可填本文件中的 Host 别名或 user@host:port。留空为直连。"
          >
            <Form.List name="proxyJump">
              {(fields, { add, remove, move }) => (
                <div className="ssh-config-chain-editor">
                  {fields.length === 0 ? (
                    <div className="ssh-config-chain-empty">直连（不经过跳板）</div>
                  ) : fields.map((field, index) => (
                    <div className="ssh-config-hop-row" key={field.key}>
                      <span className="ssh-config-hop-label">{index === 0 ? '本机 →' : '→'}</span>
                      <Form.Item {...field} name={[field.name, 'value']} noStyle>
                        <AutoComplete
                          options={jumpOptions}
                          placeholder={index === 0 ? '例如 B 或 admin@192.168.1.100:2222' : '例如 C'}
                          style={{ width: '100%' }}
                        />
                      </Form.Item>
                      <Button
                        size="small"
                        icon={<ArrowUpOutlined />}
                        disabled={index === 0}
                        aria-label="上移跳板"
                        onClick={() => move(index, index - 1)}
                      />
                      <Button
                        size="small"
                        icon={<ArrowDownOutlined />}
                        disabled={index === fields.length - 1}
                        aria-label="下移跳板"
                        onClick={() => move(index, index + 1)}
                      />
                      <Button
                        size="small"
                        icon={<MinusCircleOutlined />}
                        aria-label="移除跳板"
                        onClick={() => remove(field.name)}
                      />
                    </div>
                  ))}
                  <div className="ssh-config-chain-footer">
                    <Button
                      size="small"
                      icon={<PlusOutlined />}
                      disabled={fields.length >= 5}
                      onClick={() => add({ value: '' })}
                    >
                      添加跳板
                    </Button>
                    <span className="ssh-config-chain-preview">{chainPreview}</span>
                  </div>
                </div>
              )}
            </Form.List>
          </Form.Item>

          {editingHost?.other && editingHost.other.length > 0 ? (
            <Form.Item label="其他参数（原样保留，保存时不会改动）">
              <div className="ssh-config-other-list">
                {editingHost.other.map((directive, index) => (
                  <code key={`${directive.key}-${index}`}>
                    {directive.key} {directive.value}
                  </code>
                ))}
              </div>
            </Form.Item>
          ) : null}
        </div>
      </ModalForm>
    </div>
  );
}

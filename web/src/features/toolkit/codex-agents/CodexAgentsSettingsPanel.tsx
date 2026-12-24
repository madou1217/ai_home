import { useCallback, useEffect, useMemo, useState } from 'react';
import { Modal, Space, Spin, Table, Tag, Typography, message } from 'antd';
import {
  ControlOutlined,
  ReloadOutlined,
  RobotOutlined,
  SaveOutlined,
  UndoOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { AccountCodexAgentsSection } from '@/features/accounts/AccountCodexAgentsSection';
import { codexAgentsAPI } from '@/services/api';
import type {
  CodexAgentDriveMode,
  CodexAgentOverrideMode,
  CodexAgentsAccountSummary,
  CodexAgentsGlobalConfig,
  CodexAgentsGlobalResponse,
  CodexAgentsProfile
} from '@/types';
import CodexAgentsProfileEditor from './CodexAgentsProfileEditor';
import { cloneProfile, validateProfileClient } from './codex-agents-utils';

function describeRequestError(err: unknown, fallback: string): string {
  const resp = (err as { response?: { data?: { message?: string } } })?.response;
  return resp?.data?.message || (err instanceof Error ? err.message : fallback);
}

function overrideModeTag(mode: CodexAgentOverrideMode) {
  switch (mode) {
    case 'custom':
      return { color: 'blue', text: '账号独立配置' };
    case 'harness_default':
      return { color: 'orange', text: '强制 Harness 默认' };
    default:
      return { color: 'default', text: '继承通用' };
  }
}

/**
 * Toolkit → Codex 高级设置 → Agents：
 * 默认以 AIH Server 网关驱动为基准，同时维护 OAuth 直连驱动配置，并总览各 Codex 账号的独立覆盖。
 */
export default function CodexAgentsSettingsPanel() {
  const [data, setData] = useState<CodexAgentsGlobalResponse | null>(null);
  const [draft, setDraft] = useState<CodexAgentsGlobalConfig | null>(null);
  const [driveMode, setDriveMode] = useState<CodexAgentDriveMode>('aih_server');
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [feedback, setFeedback] = useState('');
  const [editingAccount, setEditingAccount] = useState<CodexAgentsAccountSummary | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const response = await codexAgentsAPI.getGlobal();
      setData(response);
      setDraft({
        defaultDriveMode: response.config.defaultDriveMode || 'aih_server',
        profiles: {
          aih_server: cloneProfile(response.config.profiles.aih_server),
          oauth: cloneProfile(response.config.profiles.oauth)
        }
      });
      setDriveMode(response.config.defaultDriveMode || 'aih_server');
    } catch (cause) {
      setError(describeRequestError(cause, '读取 Codex Agents 通用配置失败'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const allIssues = useMemo(() => {
    if (!draft) return [];
    return [
      ...validateProfileClient(draft.profiles.aih_server, 'aih_server', false),
      ...validateProfileClient(draft.profiles.oauth, 'oauth', false)
    ];
  }, [draft]);

  const dirty = useMemo(() => {
    if (!data || !draft) return false;
    return JSON.stringify(data.config.profiles) !== JSON.stringify(draft.profiles) ||
      (data.config.defaultDriveMode || 'aih_server') !== draft.defaultDriveMode;
  }, [data, draft]);

  const updateActiveProfile = (nextProfile: CodexAgentsProfile) => {
    if (!draft) return;
    setFeedback('');
    setDraft({
      ...draft,
      profiles: {
        ...draft.profiles,
        [driveMode]: nextProfile
      }
    });
  };

  const saveGlobal = async () => {
    if (!draft) return;
    setSaving(true);
    setError('');
    setFeedback('');
    try {
      const saved = await codexAgentsAPI.saveGlobal(draft);
      setData(saved);
      setDraft({
        defaultDriveMode: saved.config.defaultDriveMode || 'aih_server',
        profiles: {
          aih_server: cloneProfile(saved.config.profiles.aih_server),
          oauth: cloneProfile(saved.config.profiles.oauth)
        }
      });
      setFeedback('通用 Agents 配置已保存；新启动的 CLI、Desktop 与 Web 对话会按此配置调度。');
      message.success('Codex Agents 通用配置已保存');
    } catch (cause) {
      const msg = describeRequestError(cause, '保存 Codex Agents 配置失败');
      setError(msg);
      message.error(msg);
    } finally {
      setSaving(false);
    }
  };

  const resetToInherit = useCallback(async (summary: CodexAgentsAccountSummary) => {
    if (!data) return;
    try {
      await codexAgentsAPI.saveAccount(summary.accountRef, {
        mode: 'inherit',
        profiles: data.config.profiles
      });
      message.success(`已恢复 ${summary.displayName || summary.accountRef} 继承通用配置`);
      await load();
    } catch (cause) {
      message.error(describeRequestError(cause, '恢复继承失败'));
    }
  }, [data, load]);

  const accountColumns = useMemo(
    () => [
      {
        title: '账号',
        key: 'account',
        render: (_: unknown, row: CodexAgentsAccountSummary) => (
          <Space direction="vertical" size={0}>
            <Space size={6}>
              <span>{row.displayName || row.accountRef}</span>
              {!row.enabled ? <Tag bordered={false} color="default">停用</Tag> : null}
            </Space>
            {(row.displayName || row.email) ? (
              <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                {row.email ? `${row.email} · ` : ''}{row.accountRef}
              </Typography.Text>
            ) : null}
          </Space>
        )
      },
      {
        title: '认证方式',
        key: 'authKind',
        width: 100,
        render: (_: unknown, row: CodexAgentsAccountSummary) => (
          <Tag bordered={false}>{row.authKind === 'api_key' ? 'API Key' : 'OAuth'}</Tag>
        )
      },
      {
        title: '策略模式',
        key: 'overrideMode',
        width: 150,
        render: (_: unknown, row: CodexAgentsAccountSummary) => {
          const info = overrideModeTag(row.overrideMode);
          return <Tag bordered={false} color={info.color}>{info.text}</Tag>;
        }
      },
      {
        title: '已开启 Agents',
        key: 'enabledCounts',
        render: (_: unknown, row: CodexAgentsAccountSummary) => {
          const aih = row.enabledCounts?.aih_server || 0;
          const oauth = row.enabledCounts?.oauth || 0;
          return (
            <Space size={6} wrap>
              <Tag bordered={false} color={aih > 0 ? 'processing' : 'default'}>
                AIH Server: {aih}/8
              </Tag>
              <Tag bordered={false} color={oauth > 0 ? 'cyan' : 'default'}>
                OAuth: {oauth}/8
              </Tag>
            </Space>
          );
        }
      },
      {
        title: '操作',
        key: 'actions',
        width: 190,
        render: (_: unknown, row: CodexAgentsAccountSummary) => (
          <Space size={6}>
            <Button
              size="small"
              icon={<ControlOutlined />}
              onClick={() => setEditingAccount(row)}
            >
              独立配置
            </Button>
            {row.overrideMode !== 'inherit' ? (
              <Button
                size="small"
                icon={<UndoOutlined />}
                onClick={() => void resetToInherit(row)}
              >
                恢复继承
              </Button>
            ) : null}
          </Space>
        )
      }
    ],
    [resetToInherit]
  );

  return (
    <div className="aas-config-pane">
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <section className="aas-section">
          <div className="aas-section-head">
            <RobotOutlined />
            <div>
              <strong>Codex Agents 通用调度方案（默认由 AIH Server 驱动）</strong>
              <span>
                为 Orchestrator、Planner、Backend、Executor、Frontend、Reviewer、Tester、Explorer 8 个角色独立开关与可视化指派模型 / Effort；未开启项由 Codex Harness 默认调度。
              </span>
            </div>
            <Button size="small" icon={<ReloadOutlined />} onClick={() => void load()} disabled={loading}>
              刷新
            </Button>
          </div>

          {loading && !data ? (
            <div className="aas-loading">
              <Spin tip="正在读取 Codex Agents 配置" />
            </div>
          ) : error && !data ? (
            <InlineNote
              tone="error"
              action={
                <Button size="small" onClick={() => void load()}>
                  重试
                </Button>
              }
            >
              {error}
            </InlineNote>
          ) : draft && data ? (
            <>
              <CodexAgentsProfileEditor
                driveMode={driveMode}
                onDriveModeChange={setDriveMode}
                profile={draft.profiles[driveMode]}
                onProfileChange={updateActiveProfile}
                catalog={data.catalog}
                presets={data.presets}
              />

              {feedback ? <InlineNote tone="success">{feedback}</InlineNote> : null}
              {error ? <InlineNote tone="error">{error}</InlineNote> : null}

              <div className="ca-save-bar">
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {dirty
                    ? '有未保存修改；保存后同时更新 AIH Server 驱动与 OAuth 直连驱动配置。'
                    : '未做账号独立覆盖的 Codex 账号将继承此处通用配置。'}
                </Typography.Text>
                <Button
                  type="primary"
                  icon={<SaveOutlined />}
                  loading={saving}
                  disabled={allIssues.length > 0}
                  onClick={() => void saveGlobal()}
                >
                  保存通用 Agents 配置
                </Button>
              </div>
            </>
          ) : null}
        </section>

        <section className="aas-section">
          <div className="aas-section-head aas-section-head--plain">
            <div>
              <strong>账号级独立配置（优先级高于通用）</strong>
              <span>
                为单个 Codex 账号设置独立 Agents 方案或强制回归 Codex Harness 默认；也可在「账号 → 运行设置 → Agents」中编辑。
              </span>
            </div>
          </div>

          {!data || data.accountSummaries.length === 0 ? (
            <InlineNote tone="info">暂无 Codex 账号，先在「账号」页导入或登录 Codex 账号。</InlineNote>
          ) : (
            <Table
              size="small"
              rowKey="accountRef"
              pagination={false}
              dataSource={data.accountSummaries}
              columns={accountColumns}
            />
          )}
        </section>
      </Space>

      <Modal
        open={Boolean(editingAccount)}
        title={editingAccount ? `账号独立 Agents 配置 · ${editingAccount.displayName || editingAccount.accountRef}` : '账号 Agents 配置'}
        width={980}
        destroyOnHidden
        footer={<Button onClick={() => setEditingAccount(null)}>关闭</Button>}
        onCancel={() => setEditingAccount(null)}
      >
        <AccountCodexAgentsSection
          account={editingAccount}
          onSaved={() => {
            void load();
          }}
        />
      </Modal>
    </div>
  );
}

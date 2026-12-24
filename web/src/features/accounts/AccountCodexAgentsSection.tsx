import { useCallback, useEffect, useMemo, useState } from 'react';
import { Segmented, Space, Spin, Tag, Typography, message } from 'antd';
import { CheckCircleOutlined, ReloadOutlined, SaveOutlined, UndoOutlined, UserOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import CodexAgentsProfileEditor from '@/features/toolkit/codex-agents/CodexAgentsProfileEditor';
import { buildEmbeddedEffortMap, cloneProfile, validateProfileClient } from '@/features/toolkit/codex-agents/codex-agents-utils';
import { codexAgentsAPI } from '@/services/api';
import type {
  CodexAgentDriveMode,
  CodexAgentOverrideMode,
  CodexAgentsAccountConfig,
  CodexAgentsAccountResponse,
  CodexAgentsProfile
} from '@/types';

export interface AccountCodexAgentsSectionProps {
  account: { accountRef: string; displayName?: string } | null;
  onSaved?: () => void;
}

function sourceTag(source: 'account' | 'global' | 'default', accountMode: CodexAgentOverrideMode) {
  if (source === 'account') {
    return accountMode === 'harness_default'
      ? { color: 'orange', text: '账号独立 · 强制 Harness 默认' }
      : { color: 'blue', text: '账号独立配置（优先于全局）' };
  }
  if (source === 'global') {
    return { color: 'green', text: '继承 Codex 高级设置（通用）' };
  }
  return { color: 'default', text: 'Codex Harness 默认调度' };
}

function describeRequestError(err: unknown, fallback: string): string {
  const resp = (err as { response?: { data?: { message?: string } } })?.response;
  return resp?.data?.message || (err instanceof Error ? err.message : fallback);
}

/**
 * Codex 账号级 Agents 调度配置（优先级高于 Toolkit -> Codex 高级设置通用配置）。
 */
export function AccountCodexAgentsSection({ account, onSaved }: AccountCodexAgentsSectionProps) {
  const accountRef = account?.accountRef || '';
  const [data, setData] = useState<CodexAgentsAccountResponse | null>(null);
  const [draft, setDraft] = useState<CodexAgentsAccountConfig | null>(null);
  const [driveMode, setDriveMode] = useState<CodexAgentDriveMode>('aih_server');
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [feedback, setFeedback] = useState('');
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    if (!accountRef) return;
    setLoading(true);
    setError('');
    setFeedback('');
    try {
      const response = await codexAgentsAPI.getAccount(accountRef);
      setData(response);
      setDraft({
        mode: response.config.mode,
        profiles: {
          aih_server: cloneProfile(response.config.profiles.aih_server),
          oauth: cloneProfile(response.config.profiles.oauth)
        }
      });
      setDriveMode(
        response.account.authKind === 'oauth'
          ? response.global.defaultDriveMode || 'aih_server'
          : 'aih_server'
      );
    } catch (cause) {
      setError(describeRequestError(cause, '读取账号 Codex Agents 配置失败'));
    } finally {
      setLoading(false);
    }
  }, [accountRef]);

  useEffect(() => {
    void load();
  }, [load]);

  const allowCustomOAuthModels = data?.account.authKind === 'api_key';
  const embeddedEffortMap = useMemo(() => buildEmbeddedEffortMap(data?.catalog), [data?.catalog]);

  const allIssues = useMemo(() => {
    if (!draft || draft.mode !== 'custom') return [];
    return [
      ...validateProfileClient(draft.profiles.aih_server, 'aih_server', allowCustomOAuthModels, embeddedEffortMap),
      ...validateProfileClient(draft.profiles.oauth, 'oauth', allowCustomOAuthModels, embeddedEffortMap)
    ];
  }, [allowCustomOAuthModels, draft, embeddedEffortMap]);

  if (!account) return null;

  const handleModeChange = (nextMode: CodexAgentOverrideMode) => {
    if (!draft || !data) return;
    setFeedback('');
    setError('');
    if (nextMode === 'custom' && draft.mode === 'inherit') {
      // 首次切到独立配置时，用当前通用配置做起点，减少重复录入。
      setDraft({
        mode: nextMode,
        profiles: {
          aih_server: cloneProfile(data.global.profiles.aih_server),
          oauth: cloneProfile(data.global.profiles.oauth)
        }
      });
      return;
    }
    setDraft({ ...draft, mode: nextMode });
  };

  const syncFromGlobal = () => {
    if (!draft || !data) return;
    setDraft({
      ...draft,
      profiles: {
        aih_server: cloneProfile(data.global.profiles.aih_server),
        oauth: cloneProfile(data.global.profiles.oauth)
      }
    });
    message.info('已把 Codex 高级设置的通用配置复制到当前草稿，保存后生效');
  };

  const updateProfile = (nextProfile: CodexAgentsProfile) => {
    if (!draft) return;
    setDraft({
      ...draft,
      profiles: {
        ...draft.profiles,
        [driveMode]: nextProfile
      }
    });
  };

  const save = async () => {
    if (!draft || !accountRef) return;
    setSaving(true);
    setError('');
    setFeedback('');
    try {
      const saved = await codexAgentsAPI.saveAccount(accountRef, draft);
      setData(saved);
      setDraft({
        mode: saved.config.mode,
        profiles: {
          aih_server: cloneProfile(saved.config.profiles.aih_server),
          oauth: cloneProfile(saved.config.profiles.oauth)
        }
      });
      setFeedback('已保存；新启动的 Codex 会话与 Desktop 实例将按新优先级生效。');
      message.success('账号 Codex Agents 配置已保存');
      onSaved?.();
    } catch (cause) {
      const msg = describeRequestError(cause, '保存账号 Codex Agents 配置失败');
      setError(msg);
      message.error(msg);
    } finally {
      setSaving(false);
    }
  };

  const activeResolution = data?.resolution?.[driveMode];
  const badge = activeResolution ? sourceTag(activeResolution.source, activeResolution.accountMode) : null;

  return (
    <Spin spinning={loading}>
      <div className="ca-root">
        {error && !data ? (
          <InlineNote
            tone="error"
            action={
              <Button size="small" icon={<ReloadOutlined />} onClick={() => void load()}>
                重试
              </Button>
            }
          >
            {error}
          </InlineNote>
        ) : draft && data ? (
          <>
            <div className="ca-account-head">
              <Space direction="vertical" size={4}>
                <Space size={8} wrap>
                  <UserOutlined />
                  <Typography.Text strong>
                    {data.account.displayName || data.account.email || data.account.accountRef}
                  </Typography.Text>
                  <Tag bordered={false}>
                    {data.account.authKind === 'api_key' ? 'API Key' : 'OAuth'}
                  </Tag>
                  {badge ? (
                    <Tag bordered={false} color={badge.color}>
                      当前生效来源：{badge.text}
                    </Tag>
                  ) : null}
                </Space>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  账号级配置优先级高于「Toolkit → Codex 高级设置 → Agents」通用配置；OAuth 账号经 AIH Server 中转时走 AIH Server 档，直连时走 OAuth 档。
                </Typography.Text>
              </Space>

              <Space size={8} wrap>
                <Segmented
                  size="small"
                  value={draft.mode}
                  onChange={(val) => handleModeChange(val as CodexAgentOverrideMode)}
                  options={[
                    { label: '继承通用', value: 'inherit' },
                    { label: '账号独立配置', value: 'custom' },
                    { label: '强制 Harness 默认', value: 'harness_default' }
                  ]}
                />
                {draft.mode === 'custom' ? (
                  <Button size="small" icon={<UndoOutlined />} onClick={syncFromGlobal}>
                    从通用同步
                  </Button>
                ) : null}
              </Space>
            </div>

            {draft.mode === 'inherit' ? (
              <InlineNote tone="info" icon={<CheckCircleOutlined />}>
                当前选择「继承通用」：本账号不单独覆盖，启动时直接沿用 Toolkit → Codex 高级设置中的通用 Agents 方案（当前{' '}
                {data.resolution.aih_server.active || data.resolution.oauth.active
                  ? `AIH Server 开启 ${data.resolution.aih_server.enabledRoles?.length || 0} 项 / OAuth 开启 ${data.resolution.oauth.enabledRoles?.length || 0} 项`
                  : '全部关闭，使用 Codex Harness 默认调度'}
                ）。
              </InlineNote>
            ) : draft.mode === 'harness_default' ? (
              <InlineNote tone="warning">
                当前选择「强制 Harness 默认」：即使全局开启了自定义 Agents，本账号启动时也会强制关闭注入，完全交给 Codex 原生 Harness 调度。
              </InlineNote>
            ) : (
              <CodexAgentsProfileEditor
                driveMode={driveMode}
                onDriveModeChange={setDriveMode}
                profile={draft.profiles[driveMode]}
                onProfileChange={updateProfile}
                catalog={data.catalog}
                presets={data.presets}
                allowCustomOAuthModels={allowCustomOAuthModels}
              />
            )}

            {draft.mode === 'inherit' ? (
              <CodexAgentsProfileEditor
                driveMode={driveMode}
                onDriveModeChange={setDriveMode}
                profile={data.global.profiles[driveMode]}
                onProfileChange={() => {}}
                catalog={data.catalog}
                presets={data.presets}
                allowCustomOAuthModels={allowCustomOAuthModels}
                readOnly
              />
            ) : null}

            {feedback ? <InlineNote tone="success">{feedback}</InlineNote> : null}
            {error ? <InlineNote tone="error">{error}</InlineNote> : null}

            <div className="ca-save-bar">
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                优先级顺序：CLI 显式参数 &gt; 账号独立配置 &gt; Codex 高级设置通用 &gt; Harness 默认。
              </Typography.Text>
              <Button
                type="primary"
                icon={<SaveOutlined />}
                loading={saving}
                disabled={allIssues.length > 0}
                onClick={() => void save()}
              >
                保存账号 Agents 设置
              </Button>
            </div>
          </>
        ) : null}
      </div>
    </Spin>
  );
}

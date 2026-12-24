import { useCallback, useEffect, useMemo, useState } from 'react';
import { Space, Spin, Typography, message } from 'antd';
import {
  ReloadOutlined,
  RobotOutlined,
  SaveOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { codexAgentsAPI } from '@/services/api';
import type {
  CodexAgentDriveMode,
  CodexAgentsGlobalConfig,
  CodexAgentsGlobalResponse,
  CodexAgentsProfile
} from '@/types';
import CodexAgentsProfileEditor from './CodexAgentsProfileEditor';
import { buildEmbeddedEffortMap, cloneProfile, validateProfileClient } from './codex-agents-utils';

function describeRequestError(err: unknown, fallback: string): string {
  const resp = (err as { response?: { data?: { message?: string } } })?.response;
  return resp?.data?.message || (err instanceof Error ? err.message : fallback);
}

/**
 * Toolkit → Codex 高级设置 → Agents：
 * 默认以 AIH Server 网关驱动为基准，同时维护 OAuth 直连驱动通用配置。
 */
export default function CodexAgentsSettingsPanel() {
  const [data, setData] = useState<CodexAgentsGlobalResponse | null>(null);
  const [draft, setDraft] = useState<CodexAgentsGlobalConfig | null>(null);
  const [driveMode, setDriveMode] = useState<CodexAgentDriveMode>('aih_server');
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [feedback, setFeedback] = useState('');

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

  const embeddedEffortMap = useMemo(() => buildEmbeddedEffortMap(data?.catalog), [data?.catalog]);

  const allIssues = useMemo(() => {
    if (!draft) return [];
    return [
      ...validateProfileClient(draft.profiles.aih_server, 'aih_server', false, embeddedEffortMap),
      ...validateProfileClient(draft.profiles.oauth, 'oauth', false, embeddedEffortMap)
    ];
  }, [draft, embeddedEffortMap]);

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
                    : '未做账号独立覆盖的 Codex 账号将继承此处通用配置；单账号独立配置可在「账号列表 → 账号操作 → Agents 配置」中设置。'}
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
      </Space>
    </div>
  );
}

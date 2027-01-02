import { Segmented, Spin, Tag, message } from 'antd';
import { CopyOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import CodexAgentsProfileEditor from '@/features/toolkit/codex-agents/CodexAgentsProfileEditor';
import { CODEX_AGENT_ROLES, cloneProfile } from '@/features/toolkit/codex-agents/codex-agents-utils';
import type { CodexAgentDriveMode, CodexAgentsGlobalResponse } from '@/types';
import type { RequirementOrchestrationMode, RequirementSchedulerOrchestration } from './requirements-api';
import styles from './requirements.module.css';

interface Props {
  value: RequirementSchedulerOrchestration | null;
  onChange: (next: RequirementSchedulerOrchestration) => void;
  catalogData: CodexAgentsGlobalResponse | null;
  loading: boolean;
  error: string;
  onReloadCatalog: () => void;
  disabled?: boolean;
}

export function buildOrchestrationFromGlobal(
  globalData: CodexAgentsGlobalResponse,
  mode: RequirementOrchestrationMode,
  preferredDrive?: CodexAgentDriveMode
): RequirementSchedulerOrchestration {
  const driveMode: CodexAgentDriveMode = preferredDrive || globalData.config.defaultDriveMode || 'aih_server';
  const aih = globalData.config.profiles.aih_server;
  const oauth = globalData.config.profiles.oauth;
  return {
    mode,
    driveMode,
    profiles: {
      aih_server: cloneProfile(aih),
      oauth: cloneProfile(oauth)
    }
  };
}

export default function RequirementSchedulerOrchestration({
  value,
  onChange,
  catalogData,
  loading,
  error,
  onReloadCatalog,
  disabled = false
}: Props) {
  const currentMode: RequirementOrchestrationMode = value?.mode || 'single';
  const driveMode: CodexAgentDriveMode = value?.driveMode || catalogData?.config.defaultDriveMode || 'aih_server';

  function handleModeChange(nextMode: RequirementOrchestrationMode) {
    if (value) {
      onChange({ ...value, mode: nextMode });
      return;
    }
    if (catalogData) {
      onChange(buildOrchestrationFromGlobal(catalogData, nextMode));
    }
  }

  function handleSyncFromGlobal(targetMode: RequirementOrchestrationMode) {
    if (!catalogData) return;
    onChange(buildOrchestrationFromGlobal(catalogData, targetMode, driveMode));
    message.success(targetMode === 'custom' ? '已从 Codex 全局 Agents 同步为独立编排' : '已切换为继承 Codex 全局配置');
  }

  function handleDriveModeChange(nextDrive: CodexAgentDriveMode) {
    if (!value) return;
    onChange({ ...value, driveMode: nextDrive });
  }

  const activeCustomProfile = value?.profiles?.[driveMode];
  const globalProfile = catalogData?.config?.profiles?.[driveMode];
  const customEnabledCount = activeCustomProfile
    ? CODEX_AGENT_ROLES.filter((role) => activeCustomProfile.agents[role]?.enabled).length
    : 0;
  const globalEnabledCount = globalProfile
    ? CODEX_AGENT_ROLES.filter((role) => globalProfile.agents[role]?.enabled).length
    : 0;

  return (
    <div className={styles.orchRoot}>
      <div className={styles.orchModeBar}>
        <Segmented
          size="small"
          disabled={disabled}
          value={currentMode}
          onChange={(next) => handleModeChange(next as RequirementOrchestrationMode)}
          options={[
            { label: '独立多 Agent 编排', value: 'custom' },
            { label: '继承 Codex 全局 Agents', value: 'inherit_codex' },
            { label: '单执行器模式', value: 'single' }
          ]}
        />
        <div className={styles.orchModeActions}>
          {currentMode === 'custom' ? (
            <>
              <Tag bordered={false} color={customEnabledCount > 0 ? 'processing' : 'default'} style={{ marginInlineEnd: 0 }}>
                {customEnabledCount > 0 ? `已启用 ${customEnabledCount}/8 角色` : '未启用角色 · Harness 默认'}
              </Tag>
              <Button
                size="small"
                icon={<SyncOutlined />}
                disabled={disabled || !catalogData}
                onClick={() => handleSyncFromGlobal('custom')}
              >
                从 Codex 全局同步
              </Button>
            </>
          ) : null}
          {currentMode === 'inherit_codex' ? (
            <>
              <Tag bordered={false} color="cyan" style={{ marginInlineEnd: 0 }}>
                全局已启用 {globalEnabledCount}/8 角色
              </Tag>
              <Button
                size="small"
                icon={<CopyOutlined />}
                disabled={disabled || !catalogData}
                onClick={() => handleSyncFromGlobal('custom')}
              >
                复制为独立编排
              </Button>
            </>
          ) : null}
          <Button
            size="small"
            icon={<ReloadOutlined />}
            disabled={disabled || loading}
            onClick={onReloadCatalog}
          >
            刷新目录
          </Button>
        </div>
      </div>

      {error ? (
        <InlineNote
          tone="error"
          action={<Button size="small" onClick={onReloadCatalog}>重试</Button>}
        >
          {error}
        </InlineNote>
      ) : null}

      {loading && !catalogData ? (
        <div className={styles.orchLoading}>
          <Spin tip="正在读取可用模型目录与 Codex Agents 预设" />
        </div>
      ) : currentMode === 'single' ? (
        <InlineNote tone="info">
          当前为单执行器模式：每条需求由「执行端与并行控制」中的单一 Provider / Model / 账号独立执行，不注入多 Agent 子代理编排。切换到「独立多 Agent 编排」或「继承 Codex 全局 Agents」即可启用参考 Codex 高级设置的 8 角色调度、动态推理升级矩阵与独立审查门禁。
        </InlineNote>
      ) : currentMode === 'inherit_codex' ? (
        catalogData && globalProfile ? (
          <>
            <InlineNote tone="info">
              当前实时继承「Toolkit → Codex 高级设置 → Agents」的通用配置（只读预览）；新派发的 Codex 需求会话将按此配置隔离运行，非 Codex Provider 也会收到编排策略提示。如需单独调整需求调度策略，点击上方「复制为独立编排」。
            </InlineNote>
            <CodexAgentsProfileEditor
              driveMode={driveMode}
              onDriveModeChange={handleDriveModeChange}
              profile={globalProfile}
              onProfileChange={() => undefined}
              catalog={catalogData.catalog}
              presets={catalogData.presets}
              readOnly
            />
          </>
        ) : (
          <InlineNote tone="warning">未能加载 Codex 全局 Agents 配置，请点击「刷新目录」重试。</InlineNote>
        )
      ) : value && activeCustomProfile ? (
        <CodexAgentsProfileEditor
          driveMode={driveMode}
          onDriveModeChange={handleDriveModeChange}
          profile={activeCustomProfile}
          onProfileChange={(nextProfile) =>
            onChange({
              ...value,
              profiles: {
                ...value.profiles,
                [driveMode]: nextProfile
              }
            })
          }
          catalog={catalogData?.catalog}
          presets={catalogData?.presets}
          readOnly={disabled}
        />
      ) : (
        <InlineNote tone="warning">编排配置尚未初始化，请点击「刷新目录」加载预设。</InlineNote>
      )}
    </div>
  );
}

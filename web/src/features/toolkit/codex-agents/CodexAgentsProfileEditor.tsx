import { useMemo, useState } from 'react';
import {
  Collapse,
  Input,
  InputNumber,
  Segmented,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message
} from 'antd';
import {
  CheckCircleOutlined,
  CodeOutlined,
  CopyOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { writeClipboardText } from '@/utils/clipboard';
import type {
  CodexAgentDriveMode,
  CodexAgentEntry,
  CodexAgentRoleId,
  CodexAgentsDynamicEffortRule,
  CodexAgentsModelCatalog,
  CodexAgentsPresets,
  CodexAgentsProfile,
  CodexAgentsValidationIssue
} from '@/types';
import {
  CODEX_AGENT_ROLES,
  EFFORT_LABELS,
  cloneProfile,
  computeModelDistribution,
  getAvailableEffortOptions,
  getCatalogModelsForMode,
  isModelAllowed,
  renderClientPreview,
  validateProfileClient
} from './codex-agents-utils';
import './codex-agents.css';

export interface CodexAgentsProfileEditorProps {
  driveMode: CodexAgentDriveMode;
  onDriveModeChange: (mode: CodexAgentDriveMode) => void;
  profile: CodexAgentsProfile;
  onProfileChange: (next: CodexAgentsProfile) => void;
  catalog?: CodexAgentsModelCatalog;
  presets?: CodexAgentsPresets;
  allowCustomOAuthModels?: boolean;
  readOnly?: boolean;
  /** 可选显示驱动模式切换；单模式展示时也可保留切换查看双模式。 */
  showDriveModeSwitch?: boolean;
}

const ALL_FALLBACK_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];

export default function CodexAgentsProfileEditor({
  driveMode,
  onDriveModeChange,
  profile,
  onProfileChange,
  catalog,
  presets,
  allowCustomOAuthModels = false,
  readOnly = false,
  showDriveModeSwitch = true
}: CodexAgentsProfileEditorProps) {
  const [expandedInstructions, setExpandedInstructions] = useState<Record<string, boolean>>({});
  const [previewFormat, setPreviewFormat] = useState<'yaml' | 'toml'>('yaml');

  const roleMetaMap = useMemo(
    () => new Map((presets?.roles || []).map((item) => [item.id, item])),
    [presets?.roles]
  );

  const allEfforts = catalog?.allEfforts?.length ? catalog.allEfforts : ALL_FALLBACK_EFFORTS;
  const catalogModels = useMemo(
    () => getCatalogModelsForMode(catalog, driveMode, allowCustomOAuthModels),
    [allowCustomOAuthModels, catalog, driveMode]
  );
  const modelOptionMap = useMemo(
    () => new Map(catalogModels.map((item) => [item.id.toLowerCase(), item])),
    [catalogModels]
  );

  const issues = useMemo(
    () => validateProfileClient(profile, driveMode, allowCustomOAuthModels),
    [allowCustomOAuthModels, driveMode, profile]
  );

  const issuesByRole = useMemo(() => {
    const grouped = new Map<CodexAgentRoleId, CodexAgentsValidationIssue[]>();
    for (const issue of issues) {
      if (!issue.role || !issue.field.startsWith('agents.')) continue;
      const list = grouped.get(issue.role) || [];
      list.push(issue);
      grouped.set(issue.role, list);
    }
    return grouped;
  }, [issues]);

  const enabledCount = useMemo(
    () => CODEX_AGENT_ROLES.filter((role) => profile.agents[role]?.enabled).length,
    [profile.agents]
  );

  const distribution = useMemo(() => computeModelDistribution(profile), [profile]);
  const preview = useMemo(
    () => renderClientPreview(profile, driveMode, presets?.roles || []),
    [driveMode, presets?.roles, profile]
  );

  const updateAgent = (role: CodexAgentRoleId, patch: Partial<CodexAgentEntry>) => {
    const current = profile.agents[role] || { enabled: false, model: '', effort: 'high' };
    onProfileChange({
      ...profile,
      agents: {
        ...profile.agents,
        [role]: { ...current, ...patch }
      }
    });
  };

  const updateScheduler = (patch: Partial<CodexAgentsProfile['scheduler']>) => {
    onProfileChange({
      ...profile,
      scheduler: { ...profile.scheduler, ...patch }
    });
  };

  const updateConstraints = (patch: Partial<CodexAgentsProfile['constraints']>) => {
    onProfileChange({
      ...profile,
      constraints: { ...profile.constraints, ...patch }
    });
  };

  const updateMatrixRule = (
    complexity: CodexAgentsDynamicEffortRule['complexity'],
    col: 'planner' | 'executor' | 'reviewer',
    value: string
  ) => {
    onProfileChange({
      ...profile,
      dynamicEffortMatrix: profile.dynamicEffortMatrix.map((row) =>
        row.complexity === complexity ? { ...row, [col]: value } : row
      )
    });
  };

  const applyRecommendedPreset = () => {
    const preset = driveMode === 'oauth' ? presets?.oauth : presets?.aih_server;
    if (!preset) return;
    onProfileChange(cloneProfile(preset));
    message.success(`已载入 ${driveMode === 'oauth' ? 'OAuth 直连' : 'AIH Server'} 推荐 Agents 方案`);
  };

  const applyHarnessDefault = () => {
    const preset = driveMode === 'oauth' ? presets?.harnessDefault?.oauth : presets?.harnessDefault?.aih_server;
    if (preset) {
      onProfileChange(cloneProfile(preset));
    } else {
      const nextAgents = { ...profile.agents };
      for (const role of CODEX_AGENT_ROLES) {
        nextAgents[role] = { ...nextAgents[role], enabled: false };
      }
      onProfileChange({ ...profile, agents: nextAgents });
    }
    message.info('已关闭全部 Agent 开关，将使用 Codex Harness 默认调度');
  };

  const modelSelectOptions = useMemo(() => {
    const options = catalogModels.map((item) => {
      const check = isModelAllowed(item.id, profile.constraints, driveMode, allowCustomOAuthModels);
      return {
        value: item.id,
        disabled: !check.ok,
        label: (
          <Space size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
            <span>{item.id}</span>
            <Space size={4}>
              {item.providers.slice(0, 2).map((prov) => (
                <Tag key={prov} bordered={false} style={{ margin: 0, fontSize: 11 }}>
                  {prov}
                </Tag>
              ))}
              {!item.routable ? (
                <Tag bordered={false} color="default" style={{ margin: 0, fontSize: 11 }}>
                  未连账号
                </Tag>
              ) : null}
              {!check.ok ? (
                <Tag bordered={false} color="error" style={{ margin: 0, fontSize: 11 }}>
                  受限
                </Tag>
              ) : null}
            </Space>
          </Space>
        )
      };
    });
    // 确保当前已选中但不在目录里的自定义模型仍可回显。
    const known = new Set(catalogModels.map((item) => item.id.toLowerCase()));
    for (const role of CODEX_AGENT_ROLES) {
      const m = profile.agents[role]?.model?.trim();
      if (m && !known.has(m.toLowerCase())) {
        known.add(m.toLowerCase());
        options.unshift({
          value: m,
          disabled: false,
          label: (
            <Space size={6}>
              <span>{m}</span>
              <Tag bordered={false} style={{ margin: 0, fontSize: 11 }}>
                自定义
              </Tag>
            </Space>
          )
        });
      }
    }
    return options;
  }, [allowCustomOAuthModels, catalogModels, driveMode, profile.agents, profile.constraints]);

  const schedulerEffortOptions = useMemo(() => {
    return allEfforts
      .filter((effort) => effort !== 'none')
      .map((effort) => ({
        value: effort,
        label: EFFORT_LABELS[effort] || effort,
        disabled: (profile.constraints.blockedEfforts || []).some((b) => b.toLowerCase() === effort)
      }));
  }, [allEfforts, profile.constraints.blockedEfforts]);

  const matrixCellOptions = useMemo(() => {
    const allowed = new Set((profile.constraints.allowedEfforts || []).map((e) => e.toLowerCase()));
    const blocked = new Set((profile.constraints.blockedEfforts || []).map((e) => e.toLowerCase()));
    const baseEfforts = allEfforts.filter((effort) => {
      if (effort === 'none') return false;
      if (blocked.has(effort)) return false;
      if (allowed.size > 0 && !allowed.has(effort)) return false;
      return true;
    });
    return [
      { value: 'skip', label: '跳过' },
      { value: 'on_demand', label: '按需' },
      ...baseEfforts.map((effort) => ({ value: effort, label: EFFORT_LABELS[effort] || effort }))
    ];
  }, [allEfforts, profile.constraints.allowedEfforts, profile.constraints.blockedEfforts]);

  const constraintModelTags = useMemo(
    () => catalogModels.map((item) => ({ value: item.id, label: item.id })),
    [catalogModels]
  );

  return (
    <div className="ca-root">
      <div className="ca-toolbar">
        <div className="ca-toolbar-left">
          {showDriveModeSwitch ? (
            <Segmented
              size="small"
              value={driveMode}
              onChange={(val) => onDriveModeChange(val as CodexAgentDriveMode)}
              options={[
                { label: 'AIH Server 驱动（默认）', value: 'aih_server' },
                { label: 'OAuth 直连驱动', value: 'oauth' }
              ]}
            />
          ) : null}
          <Tag bordered={false} color={enabledCount > 0 ? 'processing' : 'default'}>
            {enabledCount > 0 ? `已开启 ${enabledCount} / 8 个 Agent` : '全部关闭 · Codex Harness 默认调度'}
          </Tag>
        </div>

        {!readOnly ? (
          <div className="ca-toolbar-actions">
            <Button size="small" icon={<ThunderboltOutlined />} onClick={applyRecommendedPreset}>
              载入推荐方案
            </Button>
            <Button size="small" onClick={applyHarnessDefault}>
              全部关闭（Harness 默认）
            </Button>
          </div>
        ) : null}
      </div>

      <InlineNote tone="info">
        {driveMode === 'aih_server'
          ? 'AIH Server 网关驱动（默认）：可跨 Provider 混编 GPT-6.2 Sol、Gemini 4 Neon、Gemini Helium 等模型；未开启开关的 Agent 自动沿用 Codex Harness 默认调度。'
          : allowCustomOAuthModels
            ? '直连模式（API Key 账号）：使用账号自身模型与 Codex 原生模型；未开启开关的 Agent 自动沿用 Codex Harness 默认调度。'
            : 'OAuth 直连驱动：直接连接 ChatGPT/OpenAI 上游，仅允许 Codex OAuth 原生模型，自动禁止跨 Provider 模型。'}
      </InlineNote>

      {distribution.length > 0 ? (
        <div className="ca-summary-bar" aria-label="模型资源分配">
          <span>当前已启用模型分布：</span>
          <div className="ca-dist-list">
            {distribution.map((slice) => (
              <Tag key={slice.model} bordered={false} color="blue" style={{ margin: 0 }}>
                {slice.model} · {slice.count} 角色 ({slice.percent}%)
              </Tag>
            ))}
          </div>
        </div>
      ) : null}

      <div className="ca-agents-grid">
        {CODEX_AGENT_ROLES.map((role) => {
          const meta = roleMetaMap.get(role);
          const entry = profile.agents[role] || { enabled: false, model: '', effort: 'high' };
          const modelOpt = modelOptionMap.get((entry.model || '').trim().toLowerCase());
          const effortOptions = getAvailableEffortOptions(modelOpt, profile, allEfforts);
          const roleIssues = issuesByRole.get(role) || [];
          const showAdvanced = Boolean(expandedInstructions[role]);

          return (
            <div
              key={role}
              className="ca-agent-card"
              data-enabled={entry.enabled ? 'true' : 'false'}
              data-invalid={roleIssues.length > 0 ? 'true' : 'false'}
            >
              <div className="ca-agent-head">
                <div className="ca-agent-title-wrap">
                  <RobotOutlined style={{ color: entry.enabled ? 'var(--color-accent)' : 'var(--color-text-muted)' }} />
                  <span className="ca-agent-name">{meta?.label || role}</span>
                  <Tag bordered={false} color={meta?.isPrimary ? 'cyan' : 'default'} style={{ margin: 0 }}>
                    {meta?.title || role}
                  </Tag>
                  {!entry.enabled ? (
                    <Tag bordered={false} style={{ margin: 0 }}>Harness 默认</Tag>
                  ) : null}
                </div>
                <Switch
                  size="small"
                  checked={entry.enabled}
                  disabled={readOnly}
                  aria-label={`启用 ${meta?.label || role}`}
                  onChange={(checked) => updateAgent(role, { enabled: checked })}
                />
              </div>

              <div className="ca-agent-duty">{meta?.duty || meta?.defaultDescription}</div>

              <div className="ca-agent-controls">
                <div className="ca-field">
                  <span className="ca-field-label">
                    <span>模型 (Model)</span>
                    {modelOpt && !modelOpt.routable ? (
                      <Tooltip title="当前没有启用账号直接路由该模型，保存前请确认网关/账号已配置">
                        <Typography.Text type="secondary" style={{ fontSize: 11 }}>未连账号</Typography.Text>
                      </Tooltip>
                    ) : null}
                  </span>
                  <Select
                    size="small"
                    showSearch
                    optionFilterProp="value"
                    value={entry.model || undefined}
                    disabled={readOnly || !entry.enabled}
                    options={modelSelectOptions}
                    placeholder="选择模型"
                    aria-label={`${meta?.label || role} 模型`}
                    onChange={(nextModel) => {
                      const nextOpt = modelOptionMap.get(String(nextModel).toLowerCase());
                      const nextEffortOpts = getAvailableEffortOptions(nextOpt, profile, allEfforts);
                      const validCurrent = nextEffortOpts.some(
                        (opt) => opt.value === entry.effort && !opt.disabled
                      );
                      const fallbackEffort =
                        validCurrent
                          ? entry.effort
                          : nextEffortOpts.find((opt) => !opt.disabled)?.value || entry.effort;
                      updateAgent(role, { model: String(nextModel), effort: fallbackEffort });
                    }}
                  />
                </div>

                <div className="ca-field">
                  <span className="ca-field-label">
                    <span>推理强度 (Effort)</span>
                    {modelOpt && !modelOpt.effortDeclared ? (
                      <Tooltip title="该模型未在元数据里显式声明档位阶梯，将由网关按标准阶梯对齐">
                        <Typography.Text type="secondary" style={{ fontSize: 11 }}>网关对齐</Typography.Text>
                      </Tooltip>
                    ) : null}
                  </span>
                  <Select
                    size="small"
                    value={entry.effort || undefined}
                    disabled={readOnly || !entry.enabled}
                    options={effortOptions.map((opt) => ({
                      value: opt.value,
                      disabled: opt.disabled,
                      label: opt.disabled && opt.hint ? `${opt.label} (${opt.hint})` : opt.label
                    }))}
                    placeholder="推理级别"
                    aria-label={`${meta?.label || role} 推理强度`}
                    onChange={(nextEffort) => updateAgent(role, { effort: String(nextEffort) })}
                  />
                </div>
              </div>

              <div className="ca-agent-foot">
                <div className="ca-agent-error">
                  {roleIssues.length > 0 ? roleIssues.map((item) => item.message).join('；') : null}
                </div>
                <Button
                  type="text"
                  size="small"
                  onClick={() =>
                    setExpandedInstructions((prev) => ({ ...prev, [role]: !prev[role] }))
                  }
                >
                  {showAdvanced ? '收起指令' : '角色说明与指令'}
                </Button>
              </div>

              {showAdvanced ? (
                <div className="ca-agent-advanced">
                  <div className="ca-field">
                    <span className="ca-field-label">角色描述（Codex 选人依据）</span>
                    <Input
                      size="small"
                      disabled={readOnly}
                      value={entry.description || ''}
                      placeholder={meta?.defaultDescription}
                      onChange={(e) => updateAgent(role, { description: e.target.value })}
                    />
                  </div>
                  <div className="ca-field">
                    <span className="ca-field-label">补充系统指令（可选）</span>
                    <Input.TextArea
                      rows={2}
                      disabled={readOnly}
                      value={entry.instructions || ''}
                      placeholder={meta?.defaultInstructions}
                      onChange={(e) => updateAgent(role, { instructions: e.target.value })}
                    />
                  </div>
                </div>
              ) : null}
            </div>
          );
        })}
      </div>

      <section className="ca-panel">
        <div className="ca-panel-head">
          <span className="ca-panel-head-title">
            <SettingOutlined />
            <span>调度器与动态推理升级策略</span>
          </span>
          <span className="ca-panel-head-desc">
            统一约束最低推理级别、最大并行子代理数与按任务复杂度动态调整推理强度。
          </span>
        </div>

        <div className="ca-sched-grid">
          <div className="ca-field">
            <span className="ca-field-label">最低推理级别</span>
            <Select
              size="small"
              disabled={readOnly}
              value={profile.scheduler.minEffort}
              options={schedulerEffortOptions}
              onChange={(val) => updateScheduler({ minEffort: String(val) })}
            />
          </div>
          <div className="ca-field">
            <span className="ca-field-label">默认推理级别</span>
            <Select
              size="small"
              disabled={readOnly}
              value={profile.scheduler.defaultEffort}
              options={schedulerEffortOptions}
              onChange={(val) => updateScheduler({ defaultEffort: String(val) })}
            />
          </div>
          <div className="ca-field">
            <span className="ca-field-label">最高推理级别</span>
            <Select
              size="small"
              disabled={readOnly}
              value={profile.scheduler.maxEffort}
              options={schedulerEffortOptions}
              onChange={(val) => updateScheduler({ maxEffort: String(val) })}
            />
          </div>
          <div className="ca-field">
            <span className="ca-field-label">最大并行子代理</span>
            <InputNumber
              size="small"
              min={1}
              max={16}
              disabled={readOnly}
              value={profile.scheduler.maxParallelAgents}
              onChange={(val) => updateScheduler({ maxParallelAgents: Number(val || 2) })}
              style={{ width: '100%' }}
            />
          </div>
        </div>

        <div className="ca-sched-switches">
          <div className="ca-switch-row">
            <span>动态推理升级 (dynamic_effort)</span>
            <Switch
              size="small"
              disabled={readOnly}
              checked={profile.scheduler.dynamicEffort}
              onChange={(checked) => updateScheduler({ dynamicEffort: checked })}
            />
          </div>
          <div className="ca-switch-row">
            <span>简单任务跳过 Planner (skip_planner_for_simple_tasks)</span>
            <Switch
              size="small"
              disabled={readOnly}
              checked={profile.scheduler.skipPlannerForSimpleTasks}
              onChange={(checked) => updateScheduler({ skipPlannerForSimpleTasks: checked })}
            />
          </div>
          <div className="ca-switch-row">
            <span>关键任务强制独立审查 (require_review_for_critical_tasks)</span>
            <Switch
              size="small"
              disabled={readOnly}
              checked={profile.scheduler.requireReviewForCriticalTasks}
              onChange={(checked) => updateScheduler({ requireReviewForCriticalTasks: checked })}
            />
          </div>
          <div className="ca-switch-row">
            <span>要求测试验证 (require_tests)</span>
            <Switch
              size="small"
              disabled={readOnly}
              checked={profile.scheduler.requireTests}
              onChange={(checked) => updateScheduler({ requireTests: checked })}
            />
          </div>
          <div className="ca-switch-row">
            <span>默认速度 (speed / service_tier)</span>
            <Segmented
              size="small"
              disabled={readOnly}
              value={profile.scheduler.speed}
              options={[
                { label: 'Standard', value: 'standard' },
                { label: 'Fast', value: 'fast' }
              ]}
              onChange={(val) => updateScheduler({ speed: val as 'standard' | 'fast' })}
            />
          </div>
        </div>

        {profile.scheduler.dynamicEffort ? (
          <Table
            size="small"
            pagination={false}
            rowKey="complexity"
            dataSource={profile.dynamicEffortMatrix}
            columns={[
              {
                title: '任务复杂度',
                dataIndex: 'label',
                key: 'label',
                width: 170
              },
              {
                title: 'Planner',
                key: 'planner',
                render: (_: unknown, row: CodexAgentsDynamicEffortRule) => (
                  <Select
                    size="small"
                    disabled={readOnly}
                    value={row.planner}
                    options={matrixCellOptions}
                    style={{ width: '100%', minWidth: 100 }}
                    onChange={(val) => updateMatrixRule(row.complexity, 'planner', String(val))}
                  />
                )
              },
              {
                title: 'Executor',
                key: 'executor',
                render: (_: unknown, row: CodexAgentsDynamicEffortRule) => (
                  <Select
                    size="small"
                    disabled={readOnly}
                    value={row.executor}
                    options={matrixCellOptions}
                    style={{ width: '100%', minWidth: 100 }}
                    onChange={(val) => updateMatrixRule(row.complexity, 'executor', String(val))}
                  />
                )
              },
              {
                title: 'Reviewer',
                key: 'reviewer',
                render: (_: unknown, row: CodexAgentsDynamicEffortRule) => (
                  <Select
                    size="small"
                    disabled={readOnly}
                    value={row.reviewer}
                    options={matrixCellOptions}
                    style={{ width: '100%', minWidth: 100 }}
                    onChange={(val) => updateMatrixRule(row.complexity, 'reviewer', String(val))}
                  />
                )
              }
            ]}
          />
        ) : null}
      </section>

      <Collapse
        size="small"
        items={[
          {
            key: 'constraints',
            label: (
              <Space size={8}>
                <SafetyCertificateOutlined />
                <span>硬性约束（Guardrails）</span>
                <Tag bordered={false} style={{ margin: 0 }}>
                  禁模关键词: {(profile.constraints.blockedModelPatterns || []).length} · 禁推理:{' '}
                  {(profile.constraints.blockedEfforts || []).join('/') || '无'}
                </Tag>
              </Space>
            ),
            children: (
              <div className="ca-constraints-grid">
                <div className="ca-field">
                  <span className="ca-field-label">允许模型白名单（留空表示不限白名单）</span>
                  <Select
                    size="small"
                    mode="tags"
                    disabled={readOnly}
                    value={profile.constraints.allowedModels}
                    options={constraintModelTags}
                    placeholder="输入或选择允许的模型（留空不限）"
                    onChange={(vals) => updateConstraints({ allowedModels: vals })}
                  />
                </div>
                <div className="ca-field">
                  <span className="ca-field-label">禁止模型关键词（命中即拦截）</span>
                  <Select
                    size="small"
                    mode="tags"
                    disabled={readOnly}
                    value={profile.constraints.blockedModelPatterns}
                    placeholder="如 astra, terra, luna"
                    onChange={(vals) => updateConstraints({ blockedModelPatterns: vals })}
                  />
                </div>
                <div className="ca-field">
                  <span className="ca-field-label">允许推理级别（留空表示不限）</span>
                  <Select
                    size="small"
                    mode="multiple"
                    disabled={readOnly}
                    value={profile.constraints.allowedEfforts}
                    options={allEfforts.map((e) => ({ value: e, label: EFFORT_LABELS[e] || e }))}
                    onChange={(vals) => updateConstraints({ allowedEfforts: vals })}
                  />
                </div>
                <div className="ca-field">
                  <span className="ca-field-label">禁止推理级别</span>
                  <Select
                    size="small"
                    mode="multiple"
                    disabled={readOnly}
                    value={profile.constraints.blockedEfforts}
                    options={allEfforts.map((e) => ({ value: e, label: EFFORT_LABELS[e] || e }))}
                    onChange={(vals) => updateConstraints({ blockedEfforts: vals })}
                  />
                </div>
                <div className="ca-switch-row" style={{ gridColumn: '1 / -1' }}>
                  <span>核心并发与限流代码必须经过独立 Reviewer 审查</span>
                  <Switch
                    size="small"
                    disabled={readOnly}
                    checked={profile.constraints.requireReviewerForConcurrency}
                    onChange={(checked) => updateConstraints({ requireReviewerForConcurrency: checked })}
                  />
                </div>
              </div>
            )
          },
          {
            key: 'preview',
            label: (
              <Space size={8}>
                <CodeOutlined />
                <span>生成配置预览（Harness YAML / Codex TOML）</span>
              </Space>
            ),
            children: (
              <Space direction="vertical" size={10} style={{ width: '100%' }}>
                <div className="ca-panel-head">
                  <Segmented
                    size="small"
                    value={previewFormat}
                    options={[
                      { label: 'Harness YAML 策略', value: 'yaml' },
                      { label: 'Codex 原生 TOML 注入', value: 'toml' }
                    ]}
                    onChange={(val) => setPreviewFormat(val as 'yaml' | 'toml')}
                  />
                  <Button
                    size="small"
                    icon={<CopyOutlined />}
                    onClick={() => {
                      const text = previewFormat === 'yaml' ? preview.yaml : preview.toml;
                      void writeClipboardText(text)
                        .then(() => message.success('已复制预览内容'))
                        .catch((err: unknown) =>
                          message.error(err instanceof Error ? err.message : '复制失败')
                        );
                    }}
                  >
                    复制预览
                  </Button>
                </div>
                <pre className="ca-preview-box">
                  {previewFormat === 'yaml' ? preview.yaml : preview.toml}
                </pre>
              </Space>
            )
          }
        ]}
      />

      {issues.length > 0 ? (
        <InlineNote tone="error" description={issues.map((item) => item.message).join('；')}>
          当前配置存在 {issues.length} 项约束冲突，请修正后再保存
        </InlineNote>
      ) : enabledCount === 0 ? (
        <InlineNote tone="info" icon={<CheckCircleOutlined />}>
          所有 Agent 开关当前为关闭状态；启动 Codex 时将完全遵循原生 Harness 默认调度。
        </InlineNote>
      ) : null}
    </div>
  );
}

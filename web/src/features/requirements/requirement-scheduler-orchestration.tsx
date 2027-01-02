import { useMemo, useState } from 'react';
import {
  Collapse,
  Input,
  InputNumber,
  Segmented,
  Select,
  Space,
  Spin,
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
  ReloadOutlined,
  RobotOutlined,
  SettingOutlined,
  ThunderboltOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { writeClipboardText } from '@/utils/clipboard';
import type {
  RequirementAgentEntry,
  RequirementAgentRoleId,
  RequirementDynamicEffortRule,
  RequirementOrchestrationCatalogResponse,
  RequirementOrchestrationMode,
  RequirementOrchestrationProfile,
  RequirementSchedulerOrchestration
} from './requirements-api';
import {
  EFFORT_LABELS,
  EFFORT_ORDER,
  REQUIREMENT_AGENT_ROLES,
  buildOrchestrationEmbeddedEffortMap,
  cloneOrchestrationProfile,
  computeModelDistribution,
  getAvailableEffortOptions,
  isEffortAllowed,
  renderOrchestrationPreview,
  validateOrchestrationProfile,
  type OrchestrationValidationIssue
} from './requirement-orchestration-utils';
import styles from './requirements.module.css';

const ALL_FALLBACK_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];

interface Props {
  value: RequirementSchedulerOrchestration | null;
  onChange: (next: RequirementSchedulerOrchestration) => void;
  catalogData: RequirementOrchestrationCatalogResponse | null;
  loading: boolean;
  error: string;
  onReloadCatalog: () => void;
  disabled?: boolean;
}

export function buildOrchestrationFromPresets(
  catalogData: RequirementOrchestrationCatalogResponse,
  mode: RequirementOrchestrationMode
): RequirementSchedulerOrchestration {
  const base = mode === 'custom' ? catalogData.presets.recommended : catalogData.presets.default;
  return {
    mode,
    profile: cloneOrchestrationProfile(base)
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
  const [expandedInstructions, setExpandedInstructions] = useState<Record<string, boolean>>({});
  const [previewFormat, setPreviewFormat] = useState<'yaml' | 'json'>('yaml');

  const currentMode: RequirementOrchestrationMode = value?.mode || 'single';
  const profile: RequirementOrchestrationProfile | undefined = value?.profile;

  const roleMetaMap = useMemo(
    () => new Map((catalogData?.presets?.roles || []).map((item) => [item.id, item])),
    [catalogData?.presets?.roles]
  );

  const allEfforts = catalogData?.catalog?.allEfforts?.length ? catalogData.catalog.allEfforts : ALL_FALLBACK_EFFORTS;
  const catalogModels = catalogData?.catalog?.models || [];
  const modelOptionMap = useMemo(
    () => new Map(catalogModels.map((item) => [item.id.toLowerCase(), item])),
    [catalogModels]
  );
  const embeddedEffortMap = useMemo(
    () => buildOrchestrationEmbeddedEffortMap(catalogData?.catalog),
    [catalogData?.catalog]
  );

  const issues = useMemo(
    () => (currentMode === 'custom' && profile ? validateOrchestrationProfile(profile, embeddedEffortMap) : []),
    [currentMode, embeddedEffortMap, profile]
  );

  const issuesByRole = useMemo(() => {
    const grouped = new Map<RequirementAgentRoleId, OrchestrationValidationIssue[]>();
    for (const issue of issues) {
      if (!issue.role || !issue.field.startsWith('agents.')) continue;
      const list = grouped.get(issue.role) || [];
      list.push(issue);
      grouped.set(issue.role, list);
    }
    return grouped;
  }, [issues]);

  const enabledCount = useMemo(
    () => (profile ? REQUIREMENT_AGENT_ROLES.filter((role) => profile.agents[role]?.enabled).length : 0),
    [profile]
  );

  const distribution = useMemo(
    () => (profile ? computeModelDistribution(profile) : []),
    [profile]
  );

  const preview = useMemo(
    () => (profile ? renderOrchestrationPreview(profile, catalogData?.presets?.roles || [], embeddedEffortMap) : { yaml: '', json: '' }),
    [catalogData?.presets?.roles, embeddedEffortMap, profile]
  );

  function handleModeChange(nextMode: RequirementOrchestrationMode) {
    if (nextMode === 'custom') {
      if (value && enabledCount > 0) {
        onChange({ ...value, mode: 'custom' });
        return;
      }
      if (catalogData) {
        onChange(buildOrchestrationFromPresets(catalogData, 'custom'));
        return;
      }
    }
    if (value) {
      onChange({ ...value, mode: nextMode });
    } else if (catalogData) {
      onChange(buildOrchestrationFromPresets(catalogData, nextMode));
    }
  }

  function updateProfile(nextProfile: RequirementOrchestrationProfile) {
    if (!value) return;
    onChange({ ...value, profile: nextProfile });
  }

  function updateAgent(role: RequirementAgentRoleId, patch: Partial<RequirementAgentEntry>) {
    if (!profile) return;
    const current = profile.agents[role] || { enabled: false, model: '', effort: 'high' };
    updateProfile({
      ...profile,
      agents: {
        ...profile.agents,
        [role]: { ...current, ...patch }
      }
    });
  }

  function updateScheduler(patch: Partial<RequirementOrchestrationProfile['scheduler']>) {
    if (!profile) return;
    updateProfile({
      ...profile,
      scheduler: { ...profile.scheduler, ...patch }
    });
  }

  function updateMatrixRule(
    complexity: RequirementDynamicEffortRule['complexity'],
    col: 'planner' | 'executor' | 'reviewer',
    nextVal: string
  ) {
    if (!profile) return;
    updateProfile({
      ...profile,
      dynamicEffortMatrix: profile.dynamicEffortMatrix.map((row) =>
        row.complexity === complexity ? { ...row, [col]: nextVal } : row
      )
    });
  }

  function applyRecommendedPreset() {
    if (!catalogData?.presets?.recommended) return;
    updateProfile(cloneOrchestrationProfile(catalogData.presets.recommended));
    message.success('已载入多 Agent 推荐编排方案');
  }

  function applyDefaultOff() {
    if (catalogData?.presets?.default) {
      updateProfile(cloneOrchestrationProfile(catalogData.presets.default));
    } else if (profile) {
      const nextAgents = { ...profile.agents };
      for (const role of REQUIREMENT_AGENT_ROLES) {
        nextAgents[role] = { ...nextAgents[role], enabled: false };
      }
      updateProfile({ ...profile, agents: nextAgents });
    }
    message.info('已关闭全部角色开关，将使用主执行器默认调度');
  }

  const modelSelectOptions = useMemo(() => {
    const selectable = catalogModels.filter((item) => item.routable !== false);
    const options = selectable.map((item) => {
      const embedded = item.embeddedEffort || '';
      return {
        value: item.id,
        label: (
          <Space size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
            <span>{item.id}</span>
            <Space size={4}>
              {embedded ? (
                <Tag bordered={false} color="cyan" style={{ margin: 0, fontSize: 11 }}>
                  自带 {EFFORT_LABELS[embedded] || embedded}
                </Tag>
              ) : null}
              {item.providers.slice(0, 2).map((prov) => (
                <Tag key={prov} bordered={false} style={{ margin: 0, fontSize: 11 }}>
                  {prov}
                </Tag>
              ))}
            </Space>
          </Space>
        )
      };
    });
    if (profile) {
      const known = new Set(selectable.map((item) => item.id.toLowerCase()));
      for (const role of REQUIREMENT_AGENT_ROLES) {
        const m = profile.agents[role]?.model?.trim();
        if (m && !known.has(m.toLowerCase())) {
          known.add(m.toLowerCase());
          options.unshift({
            value: m,
            label: (
              <Space size={6}>
                <span>{m}</span>
                <Tag bordered={false} style={{ margin: 0, fontSize: 11 }}>
                  暂不可用
                </Tag>
              </Space>
            )
          });
        }
      }
    }
    return options;
  }, [catalogModels, profile]);

  const schedulerEffortOptions = useMemo(
    () => allEfforts.filter((effort) => effort !== 'none').map((effort) => ({ value: effort, label: EFFORT_LABELS[effort] || effort })),
    [allEfforts]
  );

  const matrixCellOptions = useMemo(() => {
    if (!profile) return [];
    const minOrder = EFFORT_ORDER[profile.scheduler.minEffort.trim().toLowerCase()] || 0;
    const maxOrder = EFFORT_ORDER[profile.scheduler.maxEffort.trim().toLowerCase()] || 0;
    const baseEfforts = allEfforts.filter((effort) => {
      if (effort === 'none') return false;
      const order = EFFORT_ORDER[effort] || 0;
      if (minOrder && order < minOrder) return false;
      if (maxOrder && order > maxOrder) return false;
      return true;
    });
    return [
      { value: 'skip', label: '跳过' },
      { value: 'on_demand', label: '按需' },
      ...baseEfforts.map((effort) => ({ value: effort, label: EFFORT_LABELS[effort] || effort }))
    ];
  }, [allEfforts, profile]);

  return (
    <div className={styles.orchRoot}>
      <div className={styles.orchModeBar}>
        <Segmented
          size="small"
          disabled={disabled}
          value={currentMode}
          onChange={(next) => handleModeChange(next as RequirementOrchestrationMode)}
          options={[
            { label: '多 Agent 编排', value: 'custom' },
            { label: '单执行器模式', value: 'single' }
          ]}
        />
        <div className={styles.orchModeActions}>
          {currentMode === 'custom' ? (
            <>
              <Tag bordered={false} color={enabledCount > 0 ? 'processing' : 'default'} style={{ marginInlineEnd: 0 }}>
                {enabledCount > 0 ? `已开启 ${enabledCount}/8 角色` : '全部关闭 · 默认调度'}
              </Tag>
              {!disabled ? (
                <>
                  <Button
                    size="small"
                    icon={<ThunderboltOutlined />}
                    disabled={!catalogData}
                    onClick={applyRecommendedPreset}
                  >
                    载入推荐方案
                  </Button>
                  <Button size="small" onClick={applyDefaultOff}>
                    全部关闭（默认调度）
                  </Button>
                </>
              ) : null}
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
        <InlineNote tone="error" action={<Button size="small" onClick={onReloadCatalog}>重试</Button>}>
          {error}
        </InlineNote>
      ) : null}

      {loading && !catalogData ? (
        <div className={styles.orchLoading}>
          <Spin tip="正在读取可用模型目录与编排预设" />
        </div>
      ) : currentMode === 'single' ? (
        <InlineNote tone="info">
          当前为单执行器模式：每条需求由「执行端与并行控制」中的单一执行配置独立运行，不注入多 Agent 角色编排。切换到「多 Agent 编排」即可配置 8 角色分工、跨模型混编、动态推理升级矩阵与独立审查门禁。
        </InlineNote>
      ) : profile ? (
        <>
          <InlineNote tone="info">
            多 Agent 编排由需求调度器独立管理，可按角色自由混编当前可用的跨 Provider 模型；未开启开关的角色自动沿用主执行器默认策略。
          </InlineNote>

          {distribution.length > 0 ? (
            <div className={styles.orchSummaryBar} aria-label="模型资源分配">
              <span>当前已启用模型分布：</span>
              <div className={styles.orchDistList}>
                {distribution.map((slice) => (
                  <Tag key={slice.model} bordered={false} color="blue" style={{ margin: 0 }}>
                    {slice.model} · {slice.count} 角色 ({slice.percent}%)
                  </Tag>
                ))}
              </div>
            </div>
          ) : null}

          <div className={styles.orchAgentsGrid}>
            {REQUIREMENT_AGENT_ROLES.map((role) => {
              const meta = roleMetaMap.get(role);
              const entry = profile.agents[role] || { enabled: false, model: '', effort: 'high' };
              const modelOpt = modelOptionMap.get((entry.model || '').trim().toLowerCase());
              const embeddedEffort = modelOpt?.embeddedEffort || '';
              const effortOptions = getAvailableEffortOptions(modelOpt, profile, allEfforts);
              const roleIssues = issuesByRole.get(role) || [];
              const showAdvanced = Boolean(expandedInstructions[role]);
              const embeddedOutOfRange = Boolean(embeddedEffort && !isEffortAllowed(embeddedEffort, profile).ok);

              return (
                <div
                  key={role}
                  className={styles.orchAgentCard}
                  data-enabled={entry.enabled ? 'true' : 'false'}
                  data-invalid={roleIssues.length > 0 ? 'true' : 'false'}
                >
                  <div className={styles.orchAgentHead}>
                    <div className={styles.orchAgentTitleWrap}>
                      <RobotOutlined style={{ color: entry.enabled ? 'var(--color-accent)' : 'var(--color-muted)' }} />
                      <span className={styles.orchAgentName}>{meta?.label || role}</span>
                      <Tag bordered={false} color={meta?.isPrimary ? 'cyan' : 'default'} style={{ margin: 0 }}>
                        {meta?.title || role}
                      </Tag>
                      {!entry.enabled ? <Tag bordered={false} style={{ margin: 0 }}>默认调度</Tag> : null}
                    </div>
                    <Switch
                      size="small"
                      checked={entry.enabled}
                      disabled={disabled}
                      aria-label={`启用 ${meta?.label || role}`}
                      onChange={(checked) => updateAgent(role, { enabled: checked })}
                    />
                  </div>

                  <div className={styles.orchAgentDuty}>{meta?.duty || meta?.defaultDescription}</div>

                  <div className={styles.orchAgentControls}>
                    <div className={styles.orchField}>
                      <span className={styles.orchFieldLabel}><span>模型 (Model)</span></span>
                      <Select
                        size="small"
                        showSearch
                        optionFilterProp="value"
                        optionLabelProp="value"
                        value={entry.model || undefined}
                        disabled={disabled || !entry.enabled}
                        options={modelSelectOptions}
                        placeholder="选择模型"
                        aria-label={`${meta?.label || role} 模型`}
                        onChange={(nextModel) => {
                          const nextID = String(nextModel);
                          const nextOpt = modelOptionMap.get(nextID.toLowerCase());
                          const nextEmbedded = nextOpt?.embeddedEffort || '';
                          if (nextEmbedded) {
                            updateAgent(role, { model: nextID, effort: nextEmbedded });
                            return;
                          }
                          const nextEffortOpts = getAvailableEffortOptions(nextOpt, profile, allEfforts);
                          const validCurrent = nextEffortOpts.some((opt) => opt.value === entry.effort && !opt.disabled);
                          const validDefault = nextEffortOpts.some((opt) => opt.value === profile.scheduler.defaultEffort && !opt.disabled);
                          const fallbackEffort = validCurrent
                            ? entry.effort
                            : validDefault
                              ? profile.scheduler.defaultEffort
                              : nextEffortOpts.find((opt) => !opt.disabled)?.value || entry.effort;
                          updateAgent(role, { model: nextID, effort: fallbackEffort });
                        }}
                      />
                    </div>

                    <div className={styles.orchField}>
                      <span className={styles.orchFieldLabel}>
                        <span>推理强度 (Effort)</span>
                        {embeddedEffort ? (
                          <Tooltip title={`该模型变体已自带 ${EFFORT_LABELS[embeddedEffort] || embeddedEffort} 推理强度，无需单独设置`}>
                            <Typography.Text type="secondary" style={{ fontSize: 11 }}>模型自带</Typography.Text>
                          </Tooltip>
                        ) : modelOpt && !modelOpt.effortDeclared ? (
                          <Tooltip title="该模型未在元数据里显式声明档位阶梯，将由网关按标准阶梯对齐">
                            <Typography.Text type="secondary" style={{ fontSize: 11 }}>网关对齐</Typography.Text>
                          </Tooltip>
                        ) : null}
                      </span>
                      <Select
                        size="small"
                        value={embeddedEffort || entry.effort || undefined}
                        disabled={disabled || !entry.enabled || Boolean(embeddedEffort)}
                        options={
                          embeddedEffort
                            ? [{ value: embeddedEffort, disabled: false, label: `${EFFORT_LABELS[embeddedEffort] || embeddedEffort}（由模型自带）` }]
                            : effortOptions.map((opt) => ({
                                value: opt.value,
                                disabled: opt.disabled,
                                label: opt.disabled && opt.hint ? `${opt.label} (${opt.hint})` : opt.label
                              }))
                        }
                        placeholder="推理级别"
                        aria-label={`${meta?.label || role} 推理强度`}
                        onChange={(nextEffort) => updateAgent(role, { effort: String(nextEffort) })}
                      />
                    </div>
                  </div>

                  <div className={styles.orchAgentFoot}>
                    <div className={styles.orchAgentError}>
                      {roleIssues.length > 0 ? (
                        roleIssues.map((item) => item.message).join('；')
                      ) : entry.enabled && embeddedOutOfRange ? (
                        <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                          模型自带 {EFFORT_LABELS[embeddedEffort] || embeddedEffort}，按模型本身生效
                        </Typography.Text>
                      ) : null}
                    </div>
                    <Button
                      type="text"
                      size="small"
                      onClick={() => setExpandedInstructions((prev) => ({ ...prev, [role]: !prev[role] }))}
                    >
                      {showAdvanced ? '收起指令' : '角色说明与指令'}
                    </Button>
                  </div>

                  {showAdvanced ? (
                    <div className={styles.orchAgentAdvanced}>
                      <div className={styles.orchField}>
                        <span className={styles.orchFieldLabel}>角色描述（任务分工依据）</span>
                        <Input
                          size="small"
                          disabled={disabled}
                          value={entry.description || ''}
                          placeholder={meta?.defaultDescription}
                          onChange={(e) => updateAgent(role, { description: e.target.value })}
                        />
                      </div>
                      <div className={styles.orchField}>
                        <span className={styles.orchFieldLabel}>补充系统指令（可选）</span>
                        <Input.TextArea
                          rows={2}
                          disabled={disabled}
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

          <section className={styles.orchPanel}>
            <div className={styles.orchPanelHead}>
              <span className={styles.orchPanelTitle}>
                <SettingOutlined />
                <span>调度策略与动态推理升级矩阵</span>
              </span>
              <span className={styles.orchPanelDesc}>
                统一约束最低推理级别、最大并行子代理数与按任务复杂度动态调整推理强度。
              </span>
            </div>

            <div className={styles.orchSchedGrid}>
              <div className={styles.orchField}>
                <span className={styles.orchFieldLabel}>最低推理级别</span>
                <Select
                  size="small"
                  disabled={disabled}
                  value={profile.scheduler.minEffort}
                  options={schedulerEffortOptions}
                  onChange={(val) => updateScheduler({ minEffort: String(val) })}
                />
              </div>
              <div className={styles.orchField}>
                <span className={styles.orchFieldLabel}>默认推理级别</span>
                <Select
                  size="small"
                  disabled={disabled}
                  value={profile.scheduler.defaultEffort}
                  options={schedulerEffortOptions}
                  onChange={(val) => updateScheduler({ defaultEffort: String(val) })}
                />
              </div>
              <div className={styles.orchField}>
                <span className={styles.orchFieldLabel}>最高推理级别</span>
                <Select
                  size="small"
                  disabled={disabled}
                  value={profile.scheduler.maxEffort}
                  options={schedulerEffortOptions}
                  onChange={(val) => updateScheduler({ maxEffort: String(val) })}
                />
              </div>
              <div className={styles.orchField}>
                <span className={styles.orchFieldLabel}>最大并行子代理</span>
                <InputNumber
                  size="small"
                  min={1}
                  max={16}
                  disabled={disabled}
                  value={profile.scheduler.maxParallelAgents}
                  onChange={(val) => updateScheduler({ maxParallelAgents: Number(val || 2) })}
                  style={{ width: '100%' }}
                />
              </div>
            </div>

            <div className={styles.orchSchedSwitches}>
              <div className={styles.orchSwitchRow}>
                <span>动态推理升级 (dynamic_effort)</span>
                <Switch
                  size="small"
                  disabled={disabled}
                  checked={profile.scheduler.dynamicEffort}
                  onChange={(checked) => updateScheduler({ dynamicEffort: checked })}
                />
              </div>
              <div className={styles.orchSwitchRow}>
                <span>简单任务跳过 Planner</span>
                <Switch
                  size="small"
                  disabled={disabled}
                  checked={profile.scheduler.skipPlannerForSimpleTasks}
                  onChange={(checked) => updateScheduler({ skipPlannerForSimpleTasks: checked })}
                />
              </div>
              <div className={styles.orchSwitchRow}>
                <span>关键任务强制独立审查</span>
                <Switch
                  size="small"
                  disabled={disabled}
                  checked={profile.scheduler.requireReviewForCriticalTasks}
                  onChange={(checked) => updateScheduler({ requireReviewForCriticalTasks: checked })}
                />
              </div>
              <div className={styles.orchSwitchRow}>
                <span>要求构建与运行验证</span>
                <Switch
                  size="small"
                  disabled={disabled}
                  checked={profile.scheduler.requireTests}
                  onChange={(checked) => updateScheduler({ requireTests: checked })}
                />
              </div>
              <div className={styles.orchSwitchRow}>
                <span>默认速度档位</span>
                <Segmented
                  size="small"
                  disabled={disabled}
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
                  { title: '任务复杂度', dataIndex: 'label', key: 'label', width: 170 },
                  {
                    title: 'Planner',
                    key: 'planner',
                    render: (_: unknown, row: RequirementDynamicEffortRule) => (
                      <Select
                        size="small"
                        disabled={disabled}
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
                    render: (_: unknown, row: RequirementDynamicEffortRule) => (
                      <Select
                        size="small"
                        disabled={disabled}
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
                    render: (_: unknown, row: RequirementDynamicEffortRule) => (
                      <Select
                        size="small"
                        disabled={disabled}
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
                key: 'preview',
                label: (
                  <Space size={8}>
                    <CodeOutlined />
                    <span>编排策略预览（YAML / JSON）</span>
                  </Space>
                ),
                children: (
                  <Space direction="vertical" size={10} style={{ width: '100%' }}>
                    <div className={styles.orchPanelHead}>
                      <Segmented
                        size="small"
                        value={previewFormat}
                        options={[
                          { label: 'YAML 编排策略', value: 'yaml' },
                          { label: 'JSON 配置', value: 'json' }
                        ]}
                        onChange={(val) => setPreviewFormat(val as 'yaml' | 'json')}
                      />
                      <Button
                        size="small"
                        icon={<CopyOutlined />}
                        onClick={() => {
                          const text = previewFormat === 'yaml' ? preview.yaml : preview.json;
                          void writeClipboardText(text)
                            .then(() => message.success('已复制编排策略预览'))
                            .catch((err: unknown) => message.error(err instanceof Error ? err.message : '复制失败'));
                        }}
                      >
                        复制预览
                      </Button>
                    </div>
                    <pre className={styles.orchPreviewBox}>
                      {previewFormat === 'yaml' ? preview.yaml : preview.json}
                    </pre>
                  </Space>
                )
              }
            ]}
          />

          {issues.length > 0 ? (
            <InlineNote tone="error" description={issues.map((item) => item.message).join('；')}>
              当前编排存在 {issues.length} 项约束冲突，请修正后再保存
            </InlineNote>
          ) : enabledCount === 0 ? (
            <InlineNote tone="info" icon={<CheckCircleOutlined />}>
              所有角色开关当前为关闭状态；调度器将使用主执行器默认策略运行。
            </InlineNote>
          ) : null}
        </>
      ) : (
        <InlineNote tone="warning">编排配置尚未初始化，请点击「刷新目录」加载预设。</InlineNote>
      )}
    </div>
  );
}

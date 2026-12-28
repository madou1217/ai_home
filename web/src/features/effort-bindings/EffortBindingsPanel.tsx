import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Input, InputNumber, Segmented, Select, Switch } from 'antd';
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  DeleteOutlined,
  LinkOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  RollbackOutlined,
  SaveOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import { message } from 'antd';
import Button from '@/components/ui/AppButton';
import SettingSection from '@/components/ui/SettingSection';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import { InlineNote } from '@/components/ui/InlineNote';
import {
  effortBindingsAPI,
  type EffortBindingMeta,
  type EffortBindingPreview,
  type EffortBindingRule,
} from '@/services/api';
import {
  CANONICAL_EFFORTS,
  DEFAULT_PRIORITY,
  EFFORT_LABELS,
  EFFORT_SHORT_LABELS,
  findDraftConflict,
  groupDraftTiers,
  draftEdgesToInputs,
  moveDraftTier,
  rulesToDraftsBySource,
  sourceDraftDirty,
  sortDraftEdges,
  targetNodeKeyForDraft,
  buildTargetNodeOptions,
  type DraftEdge,
  type TargetNodeOption,
} from './effort-binding-presentation';
import { EffortWiringGraph } from './EffortWiringGraph';
import './effort-bindings.css';

function makeDraftId(): string {
  return 'draft-' + Math.random().toString(36).slice(2, 10) + '-' + Date.now().toString(36);
}

function extractErrorMessage(error: unknown): string {
  const e = error as { response?: { data?: { message?: string } }; message?: string };
  return e?.response?.data?.message || e?.message || '操作失败，请稍后重试';
}

export function EffortBindingsPanel() {
  const [savedRules, setSavedRules] = useState<EffortBindingRule[]>([]);
  const [drafts, setDrafts] = useState<Record<string, DraftEdge[]>>(() => rulesToDraftsBySource([]));
  const [meta, setMeta] = useState<EffortBindingMeta | null>(null);
  const [generation, setGeneration] = useState(0);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [activeSource, setActiveSource] = useState<string>('max');
  const [selectedEdgeId, setSelectedEdgeId] = useState<string | null>(null);
  const [showAllWires, setShowAllWires] = useState(false);

  const [targetKind, setTargetKind] = useState<'pool' | 'account'>('pool');
  const [providerFilter, setProviderFilter] = useState<string>('all');
  const [search, setSearch] = useState('');

  const [previewModel, setPreviewModel] = useState('');
  const [previewMode, setPreviewMode] = useState<'binding' | 'explicit'>('binding');
  const [explicitTarget, setExplicitTarget] = useState('xhigh');
  const [preview, setPreview] = useState<EffortBindingPreview | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const previewSeqRef = useRef(0);

  const applySavedRules = useCallback((rules: EffortBindingRule[], nextGeneration: number) => {
    setSavedRules(rules);
    setDrafts(rulesToDraftsBySource(rules));
    setGeneration(nextGeneration);
  }, []);

  const loadAll = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const [allRes, metaRes] = await Promise.all([effortBindingsAPI.getAll(), effortBindingsAPI.meta()]);
      applySavedRules(allRes.rules, allRes.generation);
      setMeta(metaRes);
      setPreviewModel((prev) => {
        if (prev) return prev;
        const allModels = Array.from(new Set(Object.values(metaRes.targetsByProvider || {}).flat()));
        if (allModels.includes('gpt-6.1-sol')) return 'gpt-6.1-sol';
        return allModels.sort()[0] || '';
      });
    } catch (error) {
      setLoadError(extractErrorMessage(error));
    } finally {
      setLoading(false);
    }
  }, [applySavedRules]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const activeDraft = drafts[activeSource] || [];

  const dirtySources = useMemo<string[]>(() => {
    return CANONICAL_EFFORTS.filter((s) => sourceDraftDirty(savedRules, s, drafts[s] || []));
  }, [savedRules, drafts]);

  const activeSourceDirty = dirtySources.includes(activeSource);
  const activeDraftConflict = useMemo(() => findDraftConflict(activeDraft), [activeDraft]);

  const allTargetOptions = useMemo(
    () => buildTargetNodeOptions(meta?.accounts || [], meta?.providers || []),
    [meta],
  );

  const visibleTargets = useMemo(() => {
    const wiredKeys = new Set(activeDraft.map((edge) => targetNodeKeyForDraft(edge)));
    const query = search.trim().toLowerCase();
    return allTargetOptions.filter((option) => {
      if (wiredKeys.has(option.key)) return true; // 已连线目标永不因筛选消失
      if (targetKind === 'pool' && option.kind !== 'pool') return false;
      if (targetKind === 'account' && option.kind !== 'account') return false;
      if (providerFilter !== 'all' && option.provider !== providerFilter) return false;
      if (query) {
        const hay = (option.title + ' ' + option.subTitle).toLowerCase();
        if (!hay.includes(query)) return false;
      }
      return true;
    });
  }, [allTargetOptions, activeDraft, targetKind, providerFilter, search]);

  const providerSelectOptions = useMemo(() => {
    const opts = [{ value: 'all', label: '全部 Provider' }];
    const fromPools = allTargetOptions.filter((o) => o.kind === 'pool').map((o) => o.targetProvider);
    for (const p of Array.from(new Set(fromPools)).sort()) {
      if (p !== 'auto') opts.push({ value: p, label: p });
    }
    return opts;
  }, [allTargetOptions]);

  const modelSelectOptions = useMemo(() => {
    const grouped = meta?.targetsByProvider || {};
    const seen = new Map<string, string[]>();
    for (const p of Object.keys(grouped).sort()) {
      for (const m of grouped[p] || []) {
        if (!seen.has(m)) seen.set(m, []);
        seen.get(m)!.push(p);
      }
    }
    return Array.from(seen.keys()).sort().map((m) => ({
      value: m,
      label: m + (seen.get(m)!.length === 1 ? '（' + seen.get(m)![0] + '）' : ''),
    }));
  }, [meta]);

  const buildPreviewSpec = useCallback((source: string, mode: 'binding' | 'explicit', dst: string) => {
    return mode === 'explicit' ? source + ':' + dst : source;
  }, []);

  const runPreview = useCallback(async (modelArg?: string, specArg?: string) => {
    const model = (modelArg ?? previewModel).trim();
    if (!model) {
      setPreview(null);
      return;
    }
    const spec = specArg || buildPreviewSpec(activeSource, previewMode, explicitTarget);
    const seq = ++previewSeqRef.current;
    setPreviewLoading(true);
    try {
      const result = await effortBindingsAPI.preview({ spec, model });
      if (seq === previewSeqRef.current) setPreview(result);
    } catch (error) {
      if (seq === previewSeqRef.current) {
        message.error(extractErrorMessage(error));
      }
    } finally {
      if (seq === previewSeqRef.current) setPreviewLoading(false);
    }
  }, [previewModel, buildPreviewSpec, activeSource, previewMode, explicitTarget]);

  // 初次 meta/rules 就绪后自动跑一次默认模拟（仅一次，不轮询）。
  const initialPreviewTriggered = useRef(false);
  useEffect(() => {
    if (!initialPreviewTriggered.current && previewModel && !loading) {
      initialPreviewTriggered.current = true;
      void runPreview(previewModel, activeSource);
    }
  }, [previewModel, loading, runPreview, activeSource]);

  const updateActiveDraft = useCallback((updater: (current: DraftEdge[]) => DraftEdge[]) => {
    setDrafts((prev) => ({
      ...prev,
      [activeSource]: sortDraftEdges(updater(prev[activeSource] || [])),
    }));
    setActionError('');
  }, [activeSource]);

  const handleConnectTarget = useCallback((target: TargetNodeOption, targetEffort: string) => {
    const current = drafts[activeSource] || [];
    const topPriority = groupDraftTiers(current)[0]?.priority ?? DEFAULT_PRIORITY;
    const existing = current.find((edge) => (
      targetNodeKeyForDraft(edge) === target.key
      && edge.targetEffort === targetEffort
      && edge.priority === topPriority
    ));
    if (existing) {
      setSelectedEdgeId(existing.id);
      return;
    }
    const nextEdge: DraftEdge = {
      id: makeDraftId(),
      source: activeSource,
      targetEffort,
      targetProvider: target.targetProvider,
      accountRef: target.accountRef,
      priority: topPriority,
      enabled: true,
      note: '',
    };
    setDrafts((prev) => ({
      ...prev,
      [activeSource]: sortDraftEdges([...(prev[activeSource] || []), nextEdge]),
    }));
    setSelectedEdgeId(nextEdge.id);
    setActionError('');
  }, [activeSource, drafts]);

  const handleSaveAllDirty = useCallback(async (): Promise<boolean> => {
    if (dirtySources.length === 0 || saving) return false;
    for (const source of dirtySources) {
      const conflict = findDraftConflict(drafts[source] || []);
      if (conflict) {
        setActiveSource(source);
        setActionError('档位 ' + source + ' 存在连线冲突：' + conflict);
        message.error('请先解决连线冲突再保存');
        return false;
      }
    }
    setSaving(true);
    setActionError('');
    try {
      let lastRules = savedRules;
      let lastGeneration = generation;
      for (const source of dirtySources) {
        const res = await effortBindingsAPI.replaceSource(source, draftEdgesToInputs(drafts[source] || []));
        lastRules = res.rules;
        lastGeneration = res.generation;
      }
      applySavedRules(lastRules, lastGeneration);
      message.success('Effort 连线已保存并立即生效');
      if (previewModel) {
        void runPreview(previewModel, buildPreviewSpec(activeSource, previewMode, explicitTarget));
      }
      return true;
    } catch (error) {
      setActionError(extractErrorMessage(error));
      message.error(extractErrorMessage(error));
      return false;
    } finally {
      setSaving(false);
    }
  }, [dirtySources, saving, drafts, savedRules, generation, applySavedRules, previewModel, runPreview, buildPreviewSpec, activeSource, previewMode, explicitTarget]);

  const handleDiscardAll = useCallback(() => {
    setDrafts(rulesToDraftsBySource(savedRules));
    setActionError('');
    setSelectedEdgeId(null);
  }, [savedRules]);

  const statusState: SettingStatusState = saving
    ? 'saving'
    : actionError
      ? 'error'
      : dirtySources.length > 0
        ? 'dirty'
        : 'applied';
  const statusLabel = saving
    ? '保存中'
    : actionError
      ? '保存失败'
      : dirtySources.length > 0
        ? dirtySources.length + ' 个档位未保存'
        : '已应用';

  const tiers = useMemo(() => groupDraftTiers(activeDraft), [activeDraft]);

  const targetLabelForEdge = useCallback((edge: DraftEdge): { title: string; sub: string } => {
    const key = targetNodeKeyForDraft(edge);
    const found = allTargetOptions.find((o) => o.key === key);
    if (found) return { title: found.title, sub: found.kind === 'pool' ? found.subTitle : (found.subTitle || edge.accountRef) };
    return { title: edge.accountRef || (edge.targetProvider || 'auto') + ' 池', sub: edge.accountRef || '' };
  }, [allTargetOptions]);

  return (
    <div className="effb-stack">
      <SettingSection
        title="Effort 可视化连线"
        description="客户端档位 → 目标账号/档位：把左侧客户端档位连到右侧目标池或具体账号，配置分层与回退顺序。"
        status={<SettingStatusTag status={statusState} label={statusLabel} compact />}
        extra={(
          <div className="effb-toolbar">
            <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void loadAll()}>刷新</Button>
            {dirtySources.length > 0 ? (
              <Button icon={<RollbackOutlined />} disabled={saving} onClick={handleDiscardAll}>撤销未保存</Button>
            ) : null}
            <Button
              type="primary"
              icon={<SaveOutlined />}
              loading={saving}
              disabled={dirtySources.length === 0}
              onClick={() => void handleSaveAllDirty()}
            >
              保存{dirtySources.length > 0 ? '全部改动（' + dirtySources.length + ' 档）' : ''}
            </Button>
          </div>
        )}
      >
        <div className="effb-stack">
          {loadError ? (
            <InlineNote tone="error" action={<Button size="small" onClick={() => void loadAll()}>重试</Button>}>
              {loadError}
            </InlineNote>
          ) : null}
          {actionError ? (
            <InlineNote tone="error">{actionError}</InlineNote>
          ) : null}

          <div className="effb-help-grid">
            <div className="effb-help-card">
              <div className="effb-help-title"><LinkOutlined /> --effort 是谁的 effort？</div>
              <p><code>--effort high</code> 是客户端意图（OpenCode 会话档位）：该档位有连线时走连线分层；未连线时回落到现有自动阶梯对齐算法。<code>--effort high:xhigh</code> 是本次显式映射，严格发到 xhigh，绝不静默降档。</p>
            </div>
            <div className="effb-help-card">
              <div className="effb-help-title"><SettingOutlined /> 多绑定怎么选号？</div>
              <p><code>Priority</code> 越大越先尝试，同 Priority 同一层合池（仍按网关调度权重/健康/并发挑号）；整层不可用才进入你显式画出的下一层。没画下层的唯一目标不可用时，宁可报错也不偷偷换别的档位。</p>
            </div>
            <div className="effb-help-card">
              <div className="effb-help-title"><LinkOutlined /> ultra 与防混乱规则</div>
              <p><code>ultra</code> 只连声明支持 ultra 的目标账号/模型，线上发送值安全收敛为 <code>max</code>。同一 Priority 内重叠目标不能连出两个不同档位（客户端与服务端都会拦截），保证任何时刻一个账号只对应一个目标档位。</p>
            </div>
          </div>

          <div className="effb-toolbar">
            <span className="effb-toolbar-label">右侧显示：</span>
            <Segmented
              size="small"
              value={targetKind}
              onChange={(val) => setTargetKind(val as 'pool' | 'account')}
              options={[
                { value: 'pool', label: 'Provider 账号池' },
                { value: 'account', label: '具体账号（如 codex:41）' },
              ]}
            />
            <Select
              size="small"
              style={{ width: 140 }}
              value={providerFilter}
              options={providerSelectOptions}
              onChange={(val) => setProviderFilter(val)}
              aria-label="按 Provider 筛选目标"
            />
            <Input
              size="small"
              allowClear
              style={{ width: 210 }}
              placeholder="搜索账号编号 / 邮箱"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              aria-label="搜索连线目标"
            />
            <span className="effb-toolbar-label" style={{ marginLeft: 'auto' }}>
              <Switch
                size="small"
                checked={showAllWires}
                onChange={setShowAllWires}
                aria-label="显示全部档位连线"
              />
              叠加显示其他档位连线
            </span>
          </div>

          <EffortWiringGraph
            activeSource={activeSource}
            onSelectSource={(s) => {
              setActiveSource(s);
              setSelectedEdgeId(null);
              setActionError('');
            }}
            savedRules={savedRules}
            activeDraft={activeDraft}
            dirtySources={dirtySources}
            targets={visibleTargets}
            selectedEdgeId={selectedEdgeId}
            onSelectEdge={setSelectedEdgeId}
            onConnectTarget={handleConnectTarget}
            showAllWires={showAllWires}
          />
          {activeDraftConflict ? (
            <InlineNote tone="warning">{activeDraftConflict}（草稿未保存，服务端也会拒绝同层冲突连线）</InlineNote>
          ) : activeDraft.length === 0 ? (
            <InlineNote tone="info">
              客户端档位 {activeSource} 当前没有草稿连线：运行时对该档位走现有自动阶梯对齐。点击右侧目标卡上的「接线」即可添加连线（注意：未指定较低 Priority 回退层时，唯一绑定目标不可用会如实报错而不自动换池）。
            </InlineNote>
          ) : null}
        </div>
      </SettingSection>

      <div className="effb-lower-grid">
        <SettingSection
          title={'分层与连线明细（客户端 ' + activeSource + '）'}
          description="同层多线合池；Priority 数值越大越先尝试。修改后点击上方「保存全部改动」生效。"
          extra={activeSourceDirty ? <SettingStatusTag status="dirty" label="当前档位未保存" compact /> : <SettingStatusTag status="applied" label="与服务端一致" compact />}
        >
          {tiers.length === 0 ? (
            <div className="effb-source-meta">暂无连线。可在上方目标卡选择目标档位后点「接线」，或切回左侧其他档位查看已有配置。</div>
          ) : (
            <div className="effb-tier-list">
              {tiers.map((tier, index) => (
                <div key={tier.priority} className="effb-tier-card">
                  <div className="effb-tier-card-head">
                    <div className="effb-tier-title">
                      <span>第 {index + 1} 层</span>
                      <span className="effb-tier-chip">P{tier.priority}</span>
                      <span className="effb-source-meta">{tier.edges.length} 个目标合池</span>
                    </div>
                    <div className="effb-toolbar">
                      <Button
                        size="small"
                        icon={<ArrowUpOutlined />}
                        disabled={index === 0}
                        onClick={() => updateActiveDraft((cur) => moveDraftTier(cur, tier.priority, 'up'))}
                        title="整层提前（更早尝试）"
                      />
                      <Button
                        size="small"
                        icon={<ArrowDownOutlined />}
                        disabled={index === tiers.length - 1}
                        onClick={() => updateActiveDraft((cur) => moveDraftTier(cur, tier.priority, 'down'))}
                        title="整层后移（更晚回退）"
                      />
                    </div>
                  </div>
                  {tier.edges.map((edge) => {
                    const targetInfo = targetLabelForEdge(edge);
                    return (
                      <div
                        key={edge.id}
                        className={'effb-tier-edge' + (selectedEdgeId === edge.id ? ' effb-tier-edge--selected' : '')}
                        onClick={() => setSelectedEdgeId(edge.id)}
                      >
                        <div className="effb-tier-edge-target" title={targetInfo.sub}>
                          {targetInfo.title}
                          <small>{edge.accountRef ? '固定账号 · ' : '池范围 · '}{edge.targetProvider || 'auto'}</small>
                        </div>
                        <Select
                          size="small"
                          aria-label="目标档位"
                          value={edge.targetEffort}
                          options={CANONICAL_EFFORTS.map((v) => ({
                            value: v,
                            label: v === 'ultra' ? 'ultra→max' : v,
                          }))}
                          onClick={(e) => e.stopPropagation()}
                          onChange={(val) => updateActiveDraft((cur) => cur.map((item) => item.id === edge.id ? { ...item, targetEffort: val } : item))}
                        />
                        <InputNumber
                          size="small"
                          style={{ width: '100%' }}
                          addonBefore="P"
                          aria-label="优先级"
                          value={edge.priority}
                          onChange={(val) => updateActiveDraft((cur) => cur.map((item) => item.id === edge.id ? { ...item, priority: Number(val) || 0 } : item))}
                          onClick={(e) => e.stopPropagation()}
                        />
                        <Switch
                          size="small"
                          checked={edge.enabled}
                          aria-label="启用该连线"
                          onChange={(checked) => updateActiveDraft((cur) => cur.map((item) => item.id === edge.id ? { ...item, enabled: checked } : item))}
                        />
                        <Button
                          size="small"
                          danger
                          type="text"
                          icon={<DeleteOutlined />}
                          aria-label="删除该连线"
                          title="移除连线（保存后生效）"
                          onClick={(e) => {
                            e.stopPropagation();
                            updateActiveDraft((cur) => cur.filter((item) => item.id !== edge.id));
                          }}
                        />
                      </div>
                    );
                  })}
                </div>
              ))}
            </div>
          )}
        </SettingSection>

        <SettingSection
          title="选路模拟（真实运行时同源判定）"
          description="模拟结果读取服务端已保存连线与目标能力/准入事实；改完草稿请先保存或点「保存并模拟」。"
          extra={<SettingStatusTag status={previewLoading ? 'saving' : 'saved'} label={previewLoading ? '模拟中' : '已更新'} compact />}
        >
          <div className="effb-stack">
            <div className="effb-toolbar">
              <span className="effb-toolbar-label">预览目标模型</span>
              <Select
                size="small"
                showSearch
                style={{ flex: '1 1 200px', minWidth: 160 }}
                value={previewModel || undefined}
                placeholder="选择目标模型（如 gpt-6.1-sol）"
                options={modelSelectOptions}
                onChange={(val) => {
                  setPreviewModel(val);
                  void runPreview(val);
                }}
                aria-label="预览目标模型"
              />
              <Button icon={<PlayCircleOutlined />} loading={previewLoading} onClick={() => void runPreview()}>
                运行模拟
              </Button>
              {activeSourceDirty ? (
                <Button
                  size="small"
                  type="primary"
                  ghost
                  loading={saving}
                  onClick={() => {
                    void (async () => {
                      const ok = await handleSaveAllDirty();
                      if (ok) await runPreview();
                    })();
                  }}
                >
                  保存并模拟
                </Button>
              ) : null}
            </div>
            <div className="effb-toolbar">
              <Segmented
                size="small"
                value={previewMode}
                onChange={(val) => {
                  const mode = val as 'binding' | 'explicit';
                  setPreviewMode(mode);
                  void runPreview(previewModel, buildPreviewSpec(activeSource, mode, explicitTarget));
                }}
                options={[
                  { value: 'binding', label: '持久绑定（' + activeSource + '）' },
                  { value: 'explicit', label: '显式 src:dst 映射' },
                ]}
              />
              {previewMode === 'explicit' ? (
                <span className="effb-toolbar-label">
                  <Select
                    size="small"
                    style={{ width: 96 }}
                    value={activeSource}
                    options={CANONICAL_EFFORTS.map((v) => ({ value: v, label: EFFORT_SHORT_LABELS[v] }))}
                    onChange={(val) => {
                      setActiveSource(val);
                      void runPreview(previewModel, val + ':' + explicitTarget);
                    }}
                    aria-label="显式映射源档位"
                  />
                  <span>→</span>
                  <Select
                    size="small"
                    style={{ width: 96 }}
                    value={explicitTarget}
                    options={CANONICAL_EFFORTS.map((v) => ({ value: v, label: EFFORT_SHORT_LABELS[v] }))}
                    onChange={(val) => {
                      setExplicitTarget(val);
                      void runPreview(previewModel, activeSource + ':' + val);
                    }}
                    aria-label="显式映射目标档位"
                  />
                </span>
              ) : (
                <span className="effb-source-meta">模拟档位：<code>{activeSource}</code>（{EFFORT_LABELS[activeSource]}）</span>
              )}
            </div>

            {preview ? (
              <>
                <InlineNote tone={preview.active ? 'info' : 'warning'}>{preview.note}</InlineNote>
                {preview.candidates.length === 0 ? (
                  <div className="effb-source-meta">没有候选账号匹配当前绑定的目标范围{previewModel ? '（模型 ' + previewModel + '）' : ''}。可检查是否选对了 Provider 或是否绑到了特定账号。</div>
                ) : (
                  <div className="effb-candidate-list">
                    {preview.candidates.slice(0, 40).map((candidate) => (
                      <div key={candidate.accountRef} className="effb-candidate-card">
                        <div className="effb-candidate-head">
                          <span className="effb-candidate-label" title={candidate.label}>{candidate.label}</span>
                          <span className="effb-source-meta">
                            {candidate.firstEligibleTierIndex >= 0
                              ? '首选第 ' + (candidate.firstEligibleTierIndex + 1) + ' 层 · 线上 ' + candidate.firstWireEffort
                              : (candidate.accountEnabled ? '无可命中层' : '账号已停用')}
                          </span>
                        </div>
                        <div className="effb-candidate-chain">
                          {candidate.matches.map((m) => {
                            const isFirst = m.tierIndex === candidate.firstEligibleTierIndex;
                            const why = m.eligible
                              ? '可用：目标档 ' + m.targetEffort + '，线上发送 ' + m.wireEffort
                              : !candidate.accountEnabled
                                ? '账号已停用'
                                : !m.supported
                                  ? '目标模型/账号阶梯未声明档位 ' + m.targetEffort + '（显式绑定不降档）'
                                  : !m.admissionAllowed
                                    ? '该账号 Relay Effort 准入名单不允许 ' + m.targetEffort
                                    : '当前不可用';
                            return (
                              <span
                                key={m.tierIndex}
                                title={why}
                                className={'effb-chain-chip' + (m.eligible ? ' effb-chain-chip--ok' : '') + (isFirst ? ' effb-chain-chip--first' : '')}
                              >
                                P{m.priority}:{m.targetEffort}→{m.wireEffort || '不支持'}
                              </span>
                            );
                          })}
                        </div>
                        {candidate.ladderKnown ? (
                          <div className="effb-source-meta" style={{ marginTop: 4 }}>
                            该模型在账号上的档位阶梯：{candidate.ladder.join(' / ') || '无'}
                          </div>
                        ) : null}
                      </div>
                    ))}
                  </div>
                )}
              </>
            ) : (
              <InlineNote tone="info">选择一个预览目标模型并点击「运行模拟」，即可查看每个候选账号在各层的命中档位、线上实际发送值与回退顺序。</InlineNote>
            )}
          </div>
        </SettingSection>
      </div>
      <div className="effb-source-meta">代次 generation: {generation}</div>
    </div>
  );
}

export default EffortBindingsPanel;

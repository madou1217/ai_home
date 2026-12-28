import { useActiveDeviceScope } from '@/hooks/use-device-operation-scope';
import { accountReturnRoute } from '@/services/app-navigation';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { writeClipboardText } from '@/utils/clipboard';
import ModelCapsuleCard from '@/components/models/ModelCapsuleCard';
import { EndpointCapabilityTags } from '@/components/models/EndpointCapabilityTags';
import { notifyAccountModelCatalogChanged } from '@/features/models/account-model-catalog-events';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import '@/components/mobile/mobile-icon-button.css';
import './Models.css';
import { Form, Input, Select, Switch, Tag, Tooltip, Typography, message, Grid } from 'antd';
import { ApiOutlined, ArrowLeftOutlined, CopyOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { modelsAPI } from '@/services/api';
import type {
  CustomPricing,
  ManagedOpenAIModelItem,
  Provider,
  WebUiOpenAIModelAccount,
  WebUiOpenAIModelsJob,
  WebUiOpenAIModelsResponse
} from '@/types';
import { RelayEffortSelect } from '@/features/models/RelayEffortSelect';
import { EditModelPricingModal } from '@/features/models/EditModelPricingModal';
import ModelsFilterToolbar from '@/features/models/ModelsFilterToolbar';
import ModelsEmptyState from '@/features/models/ModelsEmptyState';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import HudSkeleton from '@/components/ui/HudSkeleton';
import PaginatedList from '@/components/ui/PaginatedList';
import { ModalForm } from '@ant-design/pro-components';
import PageScaffold from '@/components/ui/PageScaffold';
import SettingSection from '@/components/ui/SettingSection';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import ProviderIcon, { providerNames } from '@/components/chat/ProviderIcon';
import {
  DEFAULT_MANUAL_MODEL_PROVIDER,
  MODEL_PROVIDERS,
  MODEL_STATUS_FILTER_OPTIONS,
  buildGlobalModelRows,
  buildManualProviderOptions,
  buildModelAccountOptions,
  countGlobalModelRowsByProvider,
  filterGlobalModelRows,
  formatUpdatedAt,
  getAccountLabel,
  getCatalogJobScopeKey,
  getGlobalModelDisplayLabel,
  getManagedModelSource,
  getModelDisplayLabel as getCatalogModelDisplayLabel,
  getVisibleModelProbeError,
  isCatalogJobActive,
  isGlobalModelVisible,
  normalizeProvider,
  pickLatestCatalogJob,
  resolveManualModelAccountForProvider,
  resolveManualModelDefaults,
  type AccountFilter,
  type GlobalModelRow,
  type ModelStatusFilter,
  type ProviderFilter
} from '@/features/models/model-catalog';
import MobileBackButton from '@/components/mobile/MobileBackButton';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';
import { useSwitchFade } from '@/hooks/use-switch-fade';
import { parseUpstreamError } from '@/utils/format-upstream-error';
import { openExternalUrl } from '@/services/open-external-url';
import {
  countOpenCodeGroups,
  filterAccountModelRows,
  formatScopedAccountTitle,
  getModelRowKey,
  type ModelGroupFilter
} from '@/features/models/account-models';


export default function Models() {
  const { provider, accountRef } = useParams<{ provider?: string; accountRef?: string }>();
  const scope = useActiveDeviceScope();
  const navigate = useNavigate();
  if ((provider !== undefined || accountRef !== undefined) && (normalizeProvider(provider || null) === 'all' || !accountRef?.trim())) {
    return (
      <PageScaffold ghost title="账号模型管理" code="MODELS">
        <InlineNote tone="error" action={<Button onClick={() => navigate(accountReturnRoute())}>返回账号</Button>}>
          账号或供应商无效，未加载全局目录。
        </InlineNote>
      </PageScaffold>
    );
  }
  return <ModelCatalog key={JSON.stringify([scope, provider, accountRef])} />;
}

function ModelCatalog() {
  const screens = Grid.useBreakpoint();
  const isMobile = !screens.md;
  const [searchParams] = useSearchParams();
  const navigate = useNavigate();
  const routeParams = useParams<{ provider?: string; accountRef?: string }>();
  const routeProvider = normalizeProvider(routeParams.provider || null);
  const routeAccountRef = String(routeParams.accountRef || '').trim();
  const scopedProvider = routeProvider === 'all' ? null : routeProvider;
  const scopedAccountRef = routeAccountRef;
  const accountScoped = Boolean(scopedProvider && scopedAccountRef);
  const pageScopeKey = accountScoped ? scopedAccountRef : 'global';
  const deviceScope = useActiveDeviceScope();
  const cacheKey = `models:${pageScopeKey}`;
  const initialCatalog = useRef<WebUiOpenAIModelsResponse | undefined>(
    readRouteSnapshot<WebUiOpenAIModelsResponse>(deviceScope, cacheKey)
  ).current;
  const [catalog, setCatalog] = useState<WebUiOpenAIModelsResponse | null>(() => initialCatalog ?? null);
  const hasCatalogRef = useRef(Boolean(initialCatalog));
  const [loading, setLoading] = useState(() => !initialCatalog);
  const [loadError, setLoadError] = useState('');
  const [catalogJob, setCatalogJob] = useState<WebUiOpenAIModelsJob | null>(null);
  const [providerFilter, setProviderFilter] = useState<ProviderFilter>(() => scopedProvider || normalizeProvider(searchParams.get('provider')));
  const [accountFilter, setAccountFilter] = useState<AccountFilter>(() => scopedAccountRef || searchParams.get('accountRef') || 'all');
  const [statusFilter, setStatusFilter] = useState<ModelStatusFilter>('all');
  const [groupFilter, setGroupFilter] = useState<ModelGroupFilter>('all');
  const [keyword, setKeyword] = useState('');
  const [manualModalOpen, setManualModalOpen] = useState(false);
  const [manualForm] = Form.useForm();
  const manualProvider = Form.useWatch('provider', manualForm) as Provider | undefined;
  const [queryKeyword, setQueryKeyword] = useState('');
  const completedCatalogJobIdsRef = useRef<Set<string>>(new Set());
  const { surfaceRef: modelListRef, switchSurface: switchModelSurface } = useSurfaceSwitch<HTMLDivElement>();
  const searchFadeRef = useRef<HTMLDivElement | null>(null);
  // 离散筛选轴点击由 switchModelSurface 执行预提交双帧过渡；搜索词防抖落地在独立子节点上做纯 opacity 轻淡入，互不叠加。
  useSwitchFade(searchFadeRef, `q:${queryKeyword}`, { scope: 'models-search-query', duration: 165 });

  useEffect(() => {
    const timer = window.setTimeout(() => setQueryKeyword(keyword), 220);
    return () => window.clearTimeout(timer);
  }, [keyword]);

  useEffect(() => {
    if (accountScoped && scopedProvider) {
      setProviderFilter(scopedProvider);
      setAccountFilter(scopedAccountRef || 'all');
      return;
    }
    setProviderFilter(normalizeProvider(searchParams.get('provider')));
    setAccountFilter(searchParams.get('accountRef') || 'all');
  }, [accountScoped, scopedAccountRef, scopedProvider, searchParams]);

  const buildCatalogRequestOptions = useCallback(() => {
    if (!accountScoped || !scopedAccountRef) return {};
    return {
      accountRef: scopedAccountRef
    };
  }, [accountScoped, scopedAccountRef]);

  const loadModels = useCallback(async (options: { refresh?: boolean; quiet?: boolean } = {}) => {
    if (!hasCatalogRef.current || !options.quiet) {
      setLoading(true);
    }
    setLoadError('');
    try {
      const payload = await modelsAPI.listOpenAICompatible(buildCatalogRequestOptions());
      hasCatalogRef.current = true;
      setCatalog(payload);
      writeRouteSnapshot(deviceScope, cacheKey, payload);
      if (!options.quiet) {
        message.success('模型缓存已重新读取');
      }
    } catch (error: any) {
      const errorMessage = error?.response?.data?.message || error?.message || '加载模型目录失败';
      setLoadError(errorMessage);
      message.error(errorMessage);
    } finally {
      setLoading(false);
    }
  }, [buildCatalogRequestOptions, cacheKey, deviceScope]);

  useEffect(() => {
    loadModels({ quiet: true });
  }, [loadModels]);

  const handleCatalogJobUpdate = useCallback((job: WebUiOpenAIModelsJob) => {
    if (getCatalogJobScopeKey(job) !== pageScopeKey) return;
    setCatalogJob(job);
    if (job.catalog) {
      hasCatalogRef.current = true;
      setCatalog(job.catalog);
      writeRouteSnapshot(deviceScope, cacheKey, job.catalog);
    }
    if (job.status !== 'succeeded' && job.status !== 'failed') return;
    if (!job.id || completedCatalogJobIdsRef.current.has(job.id)) return;
    completedCatalogJobIdsRef.current.add(job.id);
    if (job.status === 'succeeded') {
      message.success(accountScoped ? '账号模型已刷新' : '模型目录已刷新');
      return;
    }
    message.error(job.error || '刷新模型目录失败');
  }, [accountScoped, cacheKey, deviceScope, pageScopeKey]);

  useEffect(() => {
    const watcher = modelsAPI.watchOpenAICompatibleRefresh({
      onSnapshot: (jobs) => {
        const latest = pickLatestCatalogJob(jobs, pageScopeKey);
        if (!latest) return;
        setCatalogJob(latest);
        if (latest.catalog) {
          hasCatalogRef.current = true;
          setCatalog(latest.catalog);
          writeRouteSnapshot(deviceScope, cacheKey, latest.catalog);
        }
      },
      onJob: handleCatalogJobUpdate
    });
    return () => watcher.close();
  }, [cacheKey, deviceScope, handleCatalogJobUpdate, pageScopeKey]);

  const refreshModels = useCallback(async () => {
    if (!accountScoped) {
      await loadModels();
      return;
    }
    if (!scopedAccountRef) {
      message.error('当前账号缺少公开引用，请从账号列表重新进入');
      return;
    }
    setLoading(true);
    setLoadError('');
    try {
      const response = await modelsAPI.refreshOpenAICompatible(buildCatalogRequestOptions());
      setCatalogJob(response.job || null);
      if (response.job?.catalog) setCatalog(response.job.catalog);
      message.info(response.alreadyRunning ? '账号模型探测已在进行' : '账号模型探测已开始');
    } catch (error: any) {
      const errorMessage = error?.response?.data?.message || error?.message || '刷新模型目录失败';
      setLoadError(errorMessage);
      message.error(errorMessage);
    } finally {
      setLoading(false);
    }
  }, [accountScoped, buildCatalogRequestOptions, loadModels, scopedAccountRef]);

  const managedSource = useMemo<ManagedOpenAIModelItem[]>(() => getManagedModelSource(catalog), [catalog]);

  const accountOptions = useMemo<WebUiOpenAIModelAccount[]>(() => buildModelAccountOptions(
    catalog,
    managedSource,
    accountScoped && scopedProvider && scopedAccountRef ? { provider: scopedProvider, accountRef: scopedAccountRef } : null
  ), [accountScoped, catalog, managedSource, scopedAccountRef, scopedProvider]);

  const accountByRef = useMemo(() => {
    return new Map(accountOptions.map((account) => [account.accountRef, account]));
  }, [accountOptions]);

  const scopedAccount = scopedAccountRef ? accountByRef.get(scopedAccountRef) : null;
  const scopedAccountLabel = scopedAccount ? getAccountLabel(scopedAccount) : scopedAccountRef;
  const scopedAccountTitle = formatScopedAccountTitle(scopedAccountLabel, scopedProvider);

  useEffect(() => {
    if (!manualModalOpen) return;
    const provider = manualProvider || DEFAULT_MANUAL_MODEL_PROVIDER;
    const source = accountScoped && scopedAccount
      ? [scopedAccount]
      : accountOptions;
    const next = resolveManualModelAccountForProvider(
      source,
      accountByRef,
      provider,
      String(manualForm.getFieldValue('accountRef') || '')
    );
    if (!next.changed) return;
    manualForm.setFieldsValue({ accountRef: next.accountRef });
  }, [accountByRef, accountOptions, accountScoped, manualForm, manualModalOpen, manualProvider, scopedAccount]);

  const openManualModal = useCallback(() => {
    const selectedAccount = accountScoped
      ? accountByRef.get(scopedAccountRef)
      : accountFilter !== 'all' ? accountByRef.get(accountFilter) : null;
    if (accountOptions.length < 1) {
      message.warning('没有可添加模型的账号');
      return;
    }
    const preferredProvider = accountScoped && scopedProvider
      ? scopedProvider
      : selectedAccount?.provider || (providerFilter === 'all' ? DEFAULT_MANUAL_MODEL_PROVIDER : providerFilter);
    manualForm.setFieldsValue(resolveManualModelDefaults(accountOptions, selectedAccount, preferredProvider));
    setManualModalOpen(true);
  }, [accountByRef, accountFilter, accountOptions, accountScoped, manualForm, providerFilter, scopedAccountRef, scopedProvider]);

  const submitManualModel = useCallback(async (submittedValues?: Record<string, any>) => {
    const values = submittedValues && typeof submittedValues === 'object'
      ? submittedValues
      : await manualForm.validateFields();
    const account = accountByRef.get(values.accountRef);
    if (!account) {
      message.error('请选择有效账号');
      return false;
    }
    try {
      await modelsAPI.createManualModel({
        id: values.id,
        provider: account?.provider || values.provider,
        accountRef: values.accountRef,
        description: values.description,
        enabled: values.enabled !== false
      });
      message.success('模型已添加');
      setManualModalOpen(false);
      manualForm.resetFields();
      // 新增的模型必须让 chat 立刻看到：它按账号缓存模型列表（见事件模块注释）。
      notifyAccountModelCatalogChanged(values.accountRef);
      await loadModels({ quiet: true });
      return true;
    } catch (error: any) {
      message.error(error?.response?.data?.message || error?.message || '添加模型失败');
      return false;
    }
  }, [accountByRef, loadModels, manualForm]);

  /**
   * 删除手动补充的模型。探测来的模型不提供这个动作 —— 删掉也会被下一次探测写回，
   * 用户想要的是「停用」（updateModelEnabled）。
   */
  const deleteManualModel = useCallback(async (model: ManagedOpenAIModelItem) => {
    try {
      await modelsAPI.deleteModel({
        id: model.id,
        accountRef: model.accountRef,
        provider: model.provider
      });
      message.success('模型已删除');
      // chat 的模型列表按账号缓存，不通知就会停在删除前的列表（见事件模块注释）。
      notifyAccountModelCatalogChanged(model.accountRef);
      await loadModels({ quiet: true });
    } catch (error: any) {
      message.error(error?.response?.data?.message || error?.message || '删除模型失败');
    }
  }, [loadModels]);

  const updateModelEnabled = useCallback(async (model: ManagedOpenAIModelItem, enabled: boolean) => {
    try {
      await modelsAPI.updateModel({
        id: model.id,
        accountRef: model.accountRef,
        provider: model.provider,
        enabled
      });
      message.success(enabled ? '模型已启用' : '模型已停用');
      notifyAccountModelCatalogChanged(model.accountRef);
      await loadModels({ quiet: true });
    } catch (error: any) {
      message.error(error?.response?.data?.message || error?.message || '更新模型状态失败');
    }
  }, [loadModels]);

  const updateModelDefault = useCallback(async (model: ManagedOpenAIModelItem, checked: boolean) => {
    if (!checked) {
      message.info('每个账号保留一个默认模型，请直接切换到其他模型');
      return;
    }
    if (model.enabled === false) {
      message.warning('请先启用模型');
      return;
    }
    try {
      await modelsAPI.updateModel({
        id: model.id,
        accountRef: model.accountRef,
        provider: model.provider,
        enabled: true,
        defaultModel: true
      });
      message.success('默认模型已更新');
      await loadModels({ quiet: true });
    } catch (error: any) {
      message.error(error?.response?.data?.message || error?.message || '设置默认模型失败');
    }
  }, [loadModels]);

  const [pricingTarget, setPricingTarget] = useState<ManagedOpenAIModelItem | null>(null);
  const [pricingSaving, setPricingSaving] = useState(false);

  const openPricingEditor = useCallback((model: ManagedOpenAIModelItem) => {
    setPricingTarget(model);
  }, []);

  const submitModelPricing = useCallback(async (payload: {
    id: string;
    accountRef: string;
    provider: string;
    customPricing: CustomPricing | null;
  }) => {
    setPricingSaving(true);
    try {
      await modelsAPI.updateModel({
        id: payload.id,
        accountRef: payload.accountRef,
        provider: payload.provider,
        customPricing: payload.customPricing
      });
      message.success(payload.customPricing ? '模型价格已更新' : '已恢复 models.dev 原价');
      setPricingTarget(null);
      await loadModels({ quiet: true });
    } catch (error: any) {
      message.error(error?.response?.data?.message || error?.message || '更新模型价格失败');
    } finally {
      setPricingSaving(false);
    }
  }, [loadModels]);

  const accountModelRows = useMemo(() => filterAccountModelRows(managedSource, {
    provider: providerFilter,
    accountRef: accountFilter,
    status: statusFilter,
    group: groupFilter,
    query: queryKeyword.trim().toLowerCase()
  }, (model) => getAccountLabel(accountByRef.get(model.accountRef) || { provider: model.provider, displayName: '', email: '', accountRef: model.accountRef })), [accountByRef, accountFilter, managedSource, providerFilter, queryKeyword, statusFilter, groupFilter]);

  const globalModelRows = useMemo<GlobalModelRow[]>(
    () => buildGlobalModelRows(catalog, managedSource, accountByRef),
    [accountByRef, catalog, managedSource]
  );

  const globalRows = useMemo(() => filterGlobalModelRows(globalModelRows, {
    provider: providerFilter,
    account: accountFilter,
    status: statusFilter,
    query: queryKeyword.trim().toLowerCase()
  }), [accountFilter, globalModelRows, providerFilter, queryKeyword, statusFilter]);

  const providerCounts = useMemo(() => countGlobalModelRowsByProvider(globalModelRows, {
    account: accountFilter,
    status: statusFilter,
    query: queryKeyword.trim().toLowerCase()
  }), [accountFilter, globalModelRows, queryKeyword, statusFilter]);

  const metricSource = accountScoped
    ? managedSource.filter((model) => model.accountRef === scopedAccountRef)
    : managedSource;

  const isOpenCodeScoped = (accountScoped && scopedProvider === 'opencode') || (!accountScoped && providerFilter === 'opencode');
  const {
    go: openCodeGoCount,
    zen: openCodeZenCount,
    free: openCodeFreeCount
  } = countOpenCodeGroups(metricSource);
  const visibleUnionCount = accountScoped
    ? metricSource.filter((model) => model.enabled !== false).length
    : globalModelRows.filter(isGlobalModelVisible).length;
  const manualCount = metricSource.filter((model) => model.manual).length;
  const globalProbeError = getVisibleModelProbeError(catalog);
  const refreshing = loading || isCatalogJobActive(catalogJob);
  const refreshFailureMessage = loadError || (catalogJob?.status === 'failed' ? catalogJob.error || '刷新模型目录失败' : '');
  const updatedAtTimestamp = Number(catalog?.updatedAt || 0);
  const refreshStatus: { state: SettingStatusState; label: string; detail?: string } = refreshing
    ? {
      state: 'saving',
      label: '刷新中',
      detail: catalogJob?.status === 'queued' ? '探测任务排队中' : '正在刷新模型目录'
    }
    : refreshFailureMessage
      ? {
        state: 'error',
        label: '刷新失败',
        detail: refreshFailureMessage
      }
      : updatedAtTimestamp > 0
        ? {
          state: 'applied',
          label: `已刷新（${formatUpdatedAt(updatedAtTimestamp)}）`,
          detail: catalog?.cached ? '当前展示已缓存目录' : '当前展示最新探测结果'
        }
        : {
          state: 'unset',
          label: '未刷新',
          detail: '尚未完成模型目录探测'
        };
  const hasCatalogModels = accountScoped ? metricSource.length > 0 : globalModelRows.length > 0;
  const displayedRowCount = accountScoped ? accountModelRows.length : globalRows.length;
  const hasActiveFilters = Boolean(
    keyword.trim()
    || statusFilter !== 'all'
    || groupFilter !== 'all'
    || (!accountScoped && (providerFilter !== 'all' || accountFilter !== 'all'))
  );
  const resetFilters = useCallback(() => {
    switchModelSurface(() => {
      if (!accountScoped) {
        setProviderFilter('all');
        setAccountFilter('all');
      }
      setStatusFilter('all');
      setGroupFilter('all');
      setKeyword('');
    });
  }, [accountScoped, switchModelSurface]);
  const manualAccountOptionSource = accountScoped && scopedAccount
    ? [scopedAccount]
    : accountOptions.filter((account) => account.provider === (manualProvider || DEFAULT_MANUAL_MODEL_PROVIDER));
  const manualAccountOptions = manualAccountOptionSource
    .map((account) => ({
      label: getAccountLabel(account),
      value: account.accountRef
    }));
  const manualProviderOptions = buildManualProviderOptions(accountOptions);
  const canCreateManualModel = accountScoped
    ? Boolean(scopedAccount)
    : accountOptions.length > 0;
  const manualModelUnavailableReason = accountScoped
    ? '未找到当前账号'
    : '没有可添加模型的账号';

  const copyModelId = async (modelId: string) => {
    try {
      await writeClipboardText(modelId);
      message.success('模型 ID 已复制');
    } catch (_error) {
      message.error('复制失败');
    }
  };

  // 上游探测的 display_name(如 kimi 的 "K2.7 Coding")与模型 id 可能完全不同,
  // 标题优先显示 displayName 与 CLI /model 选择器对齐,真实 id 收进副标题。
  const getModelDisplayLabel = (provider: string, id: string) => getCatalogModelDisplayLabel(catalog, provider, id);

  // 手机端头部只放得下图标按钮：这里若沿用带文案的 Button，会和相邻图标按钮
  // 一起把刷新按钮挤出 390px 视口（父容器裁剪，横向溢出门禁看不见）。
  const renderManualModelButton = (iconOnly = false) => (
    <Tooltip title={canCreateManualModel ? '' : manualModelUnavailableReason}>
      <span>
        {iconOnly ? (
          <button
            type="button"
            className="m-icon-btn"
            aria-label="添加模型"
            disabled={!canCreateManualModel}
            onClick={openManualModal}
          >
            <PlusOutlined />
          </button>
        ) : (
          <Button
            disabled={!canCreateManualModel}
            icon={<PlusOutlined />}
            onClick={openManualModal}
          >
            添加模型
          </Button>
        )}
      </span>
    </Tooltip>
  );

  const renderModelRow = (model: ManagedOpenAIModelItem) => {
    const enabled = model.enabled !== false;
    const rowKey = getModelRowKey(model);
    const displayLabel = getModelDisplayLabel(model.provider, model.id);
    return (
      <div key={rowKey} data-flip-key={rowKey} className="models-capsule-slot">
        <ModelCapsuleCard
          modelId={model.id}
          displayName={displayLabel}
          provider={model.provider || model.owned_by || 'ai'}
          accountRef={model.accountRef}
          enabled={enabled}
          isDefault={Boolean(model.defaultModel)}
          pricing={{
            input: model.metadata?.cost?.input,
            output: model.metadata?.cost?.output,
            cacheRead: model.metadata?.cost?.cacheRead,
            cacheWrite: model.metadata?.cost?.cacheWrite,
            cacheWrite1h: model.metadata?.cost?.cacheWrite1h
          }}
          catalogMeta={{
            status: model.metadata?.metadataStatus,
            source: model.metadata?.metadataSource || model.metadata?.source?.id,
            authority: model.metadata?.metadataAuthority ?? model.metadata?.source?.authority,
            fetchedAt: model.metadata?.metadataFetchedAt || model.metadata?.source?.fetchedAt,
            stale: model.metadata?.metadataStale ?? model.metadata?.source?.stale
          }}
          pricingMeta={model.metadata?.pricing}
          customPricing={model.customPricing}
          effortControl={<RelayEffortSelect model={model} onSaved={() => loadModels({ quiet: true })} />}
          onEditPricing={() => openPricingEditor(model)}
          onToggleEnabled={(checked) => updateModelEnabled(model, checked)}
          onSetDefault={!model.defaultModel && enabled ? () => updateModelDefault(model, true) : undefined}
          onCopyId={() => copyModelId(model.id)}
          // 只有手动补充的模型能删：探测来的删掉会被下一次探测写回。
          onDelete={model.manual ? () => deleteManualModel(model) : undefined}
        />
      </div>
    );
  };

  const renderGlobalModelRow = (model: GlobalModelRow) => {
    const visible = isGlobalModelVisible(model);
    const displayLabel = getGlobalModelDisplayLabel(catalog, model);
    const accountTotal = model.enabledCount + model.disabledCount;
    const enabledRatio = accountTotal > 0 ? Math.round((model.enabledCount / accountTotal) * 100) : 0;
    const subtitleText = `${displayLabel ? `${model.id} · ` : ''}${model.object || 'model'} · ${model.owned_by || 'aih'}`;
    return (
      <article className={`models-global-row hud-panel hud-panel--sm ${visible ? '' : 'models-global-row--disabled'}`.trim()} key={model.id} data-flip-key={model.id}>
        <div className="models-global-head">
          <div className="models-global-title-group">
            <h3 title={model.id}>{displayLabel || model.id}</h3>
            <Tooltip title="复制模型 ID">
              <Button
                className="copy-icon-btn"
                type="text"
                size="small"
                aria-label={`复制模型 ID ${model.id}`}
                icon={<CopyOutlined />}
                onClick={() => copyModelId(model.id)}
              />
            </Tooltip>
          </div>
          <div
            className={`models-account-badge${model.enabledCount > 0 ? ' is-online' : ''}`}
            title={`启用账号 ${model.enabledCount}${model.disabledCount > 0 ? ` · 停用账号 ${model.disabledCount}` : ''}`}
          >
            <span className="models-account-badge-num">{model.enabledCount}</span>
            <span className="models-account-badge-unit">启用</span>
            {model.disabledCount > 0 ? <span className="models-account-badge-off">/ {model.disabledCount} 停</span> : null}
          </div>
        </div>
        <div className="models-global-providers">
          {model.providers.length > 0 ? model.providers.map((provider) => (
            <Tag className="models-provider-tag" key={provider}>
              <ProviderIcon provider={provider} size={12} />
              <span>{providerNames[provider]}</span>
            </Tag>
          )) : <Tag className="models-provider-tag">未知来源</Tag>}
          {!visible ? <Tag className="models-provider-tag">不可见</Tag> : null}
          {model.manualCount > 0 ? <Tag color="processing" className="models-provider-tag">手动 {model.manualCount}</Tag> : null}
          <EndpointCapabilityTags
            paths={model.supported_endpoints}
            capabilities={model.endpoint_capabilities}
          />
        </div>
        <p className="models-global-subtitle" title={subtitleText}>{subtitleText}</p>
        <div className="models-global-coverage" aria-hidden="true">
          <span style={{ width: `${enabledRatio}%` }} />
        </div>
      </article>
    );
  };

  return (
    <PageScaffold ghost
      code="MODELS"
      title={accountScoped ? '账号模型管理' : '全局模型目录'}
      subTitle={accountScoped
        ? `${scopedAccountTitle} 的独立模型开关和手动补充。`
        : '按模型聚合展示可见状态；客户端看到的是所有启用账号模型的去重合集。'}
      extra={isMobile ? (
        <div className="m-header-actions">
          {accountScoped ? (
            <MobileBackButton className="m-icon-btn" title="返回账号" onClick={() => navigate(accountReturnRoute(scopedProvider, scopedAccountRef))} />
          ) : null}
          {renderManualModelButton(true)}
          <button
            className="m-icon-btn primary"
            aria-label="刷新模型"
            disabled={loading || isCatalogJobActive(catalogJob)}
            onClick={refreshModels}
          >
            <ReloadOutlined spin={loading || isCatalogJobActive(catalogJob)} />
          </button>
        </div>
      ) : [
        accountScoped && (
          <Button key="back" icon={<ArrowLeftOutlined />} onClick={() => navigate(accountReturnRoute(scopedProvider, scopedAccountRef))}>
            返回账号
          </Button>
        ),
        renderManualModelButton(),
        <Button
          key="refresh"
          type="primary"
          icon={<ReloadOutlined />}
          loading={loading || isCatalogJobActive(catalogJob)}
          onClick={refreshModels}
        >
          刷新模型
        </Button>
      ].filter(Boolean)}
    >
      {globalProbeError ? (() => {
        const probeError = parseUpstreamError(globalProbeError);
        return (
          <div className="models-probe-status" role="status">
            <SettingStatusTag
              status={catalog?.source === 'remote' ? 'dirty' : 'error'}
              label="部分账号探测失败"
              compact
              live="off"
            />
            {probeError.statusCode ? <Tag color="error">HTTP {probeError.statusCode}</Tag> : null}
            <span className="models-probe-status-message" title={probeError.message}>{probeError.message}</span>
            {probeError.url ? (
              <Typography.Link
                href={probeError.url}
                target="_blank"
                rel="noreferrer"
                className="models-probe-status-link"
                onClick={(event) => {
                  event.preventDefault();
                  void openExternalUrl(probeError.url).catch(() => message.error('无法打开外部链接'));
                }}
              >
                提交上游 issue ›
              </Typography.Link>
            ) : null}
            <Typography.Text
              type="secondary"
              copyable={{ text: probeError.raw, tooltips: ['复制原始错误', '已复制'] }}
              className="models-probe-status-copy"
            >
              原始错误
            </Typography.Text>
          </div>
        );
      })() : null}

      <SettingSection
        className="models-catalog-section"
        title={accountScoped ? '当前账号模型' : '模型目录'}
        description={accountScoped
          ? `${scopedAccountTitle} · 账号模型 ${metricSource.length} 个 · 已启用 ${visibleUnionCount} 个${manualCount > 0 ? ` · 手动 ${manualCount} 个` : ''}`
          : `端点 ${catalog?.endpoint || '/v1/models'} · 可见模型 ${visibleUnionCount} 个 · 账号模型 ${metricSource.length} 个${manualCount > 0 ? ` · 手动 ${manualCount} 个` : ''}`}
        status={(
          <SettingStatusTag
            status={refreshStatus.state}
            label={refreshStatus.label}
            detail={refreshStatus.detail}
            compact
          />
        )}
      >
        {refreshFailureMessage && displayedRowCount > 0 ? (
          <details className="models-refresh-error">
            <summary>
              <span aria-hidden="true">⚠</span>
              <span>查看刷新失败详情</span>
            </summary>
            <p>{refreshFailureMessage}</p>
          </details>
        ) : null}

        {accountScoped ? (
          <div className="models-account-context">
            <div className="models-account-context-main">
              {scopedProvider ? <ProviderIcon provider={scopedProvider} size={20} /> : <ApiOutlined />}
              <div>
                <strong>{scopedAccountTitle}</strong>
              </div>
            </div>
            <div className="models-account-context-stats">
              <span>{metricSource.length} 个账号模型</span>
              <span>{visibleUnionCount} 个启用</span>
              {manualCount > 0 ? <span>{manualCount} 个手动</span> : null}
            </div>
          </div>
        ) : null}

        <ModelsFilterToolbar
          accountScoped={accountScoped}
          providerFilter={providerFilter}
          providerCounts={providerCounts}
          accountFilter={accountFilter}
          accountOptions={accountOptions}
          keyword={keyword}
          isOpenCodeScoped={isOpenCodeScoped}
          groupFilter={groupFilter}
          totalScopedCount={metricSource.length}
          openCodeGoCount={openCodeGoCount}
          openCodeZenCount={openCodeZenCount}
          openCodeFreeCount={openCodeFreeCount}
          statusFilter={statusFilter}
          onProviderChange={(next) => {
            const providerOrder: readonly ProviderFilter[] = ['all', ...MODEL_PROVIDERS];
            switchModelSurface(() => {
              setProviderFilter(next);
              setAccountFilter('all');
            }, {
              slot: 'provider',
              current: providerFilter,
              next,
              direction: resolveOrderedDirection(providerOrder, providerFilter, next)
            });
          }}
          onAccountChange={(value) => {
            switchModelSurface(() => setAccountFilter(value), {
              slot: 'account',
              current: accountFilter,
              next: value
            });
          }}
          onKeywordChange={setKeyword}
          onGroupChange={(next) => {
            const groupOrder: readonly ModelGroupFilter[] = ['all', 'go', 'zen', 'free'];
            switchModelSurface(() => setGroupFilter(next), {
              slot: 'group',
              current: groupFilter,
              next,
              direction: resolveOrderedDirection(groupOrder, groupFilter, next)
            });
          }}
          onStatusChange={(next) => {
            const statusOrder = MODEL_STATUS_FILTER_OPTIONS.map((item) => item.value);
            switchModelSurface(() => setStatusFilter(next), {
              slot: 'status',
              current: statusFilter,
              next,
              direction: resolveOrderedDirection(statusOrder, statusFilter, next)
            });
          }}
        />

        <div ref={modelListRef}>
          <div ref={searchFadeRef}>
            {loading && !catalog && !refreshFailureMessage ? (
              <HudSkeleton variant="models" count={6} label="正在读取模型目录" />
            ) : displayedRowCount === 0 ? (
              <ModelsEmptyState
                accountScoped={accountScoped}
                hasCatalogModels={hasCatalogModels}
                hasAccounts={accountOptions.length > 0}
                hasActiveFilters={hasActiveFilters}
                refreshing={refreshing}
                refreshError={refreshFailureMessage}
                canCreateManualModel={canCreateManualModel}
                onRefresh={() => void refreshModels()}
                onResetFilters={resetFilters}
                onAddManualModel={openManualModal}
                onGoAccounts={() => navigate(accountReturnRoute(scopedProvider, scopedAccountRef))}
              />
            ) : accountScoped ? (
              <PaginatedList<ManagedOpenAIModelItem>
                className="models-list models-list--account"
                items={accountModelRows}
                pageSize={16}
                emptyText="暂无模型"
                renderItem={(model) => renderModelRow(model)}
              />
            ) : (
              <PaginatedList<GlobalModelRow>
                className="models-list models-list--global"
                items={globalRows}
                pageSize={24}
                emptyText="暂无模型"
                renderItem={(model) => renderGlobalModelRow(model)}
              />
            )}
          </div>
        </div>
      </SettingSection>

      <EditModelPricingModal
        open={pricingTarget !== null}
        target={pricingTarget ? {
          id: pricingTarget.id,
          accountRef: pricingTarget.accountRef,
          provider: pricingTarget.provider,
          customPricing: pricingTarget.customPricing
        } : null}
        submitting={pricingSaving}
        onDismiss={() => setPricingTarget(null)}
        onSubmit={submitModelPricing}
      />

      <ModalForm
        title="手动添加模型"
        open={manualModalOpen}
        onOpenChange={setManualModalOpen}
        form={manualForm}
        layout="vertical"
        initialValues={{ provider: DEFAULT_MANUAL_MODEL_PROVIDER, enabled: true }}
        onFinish={submitManualModel}
        submitter={{
          searchConfig: {
            submitText: '添加',
            resetText: '取消',
          },
        }}
        modalProps={{
          destroyOnClose: true,
        }}
      >
        <div className="models-manual-form">
          <Form.Item
            name="provider"
            label="Provider"
            rules={[{ required: true, message: '请选择 Provider' }]}
          >
            <Select
              disabled={accountScoped}
              options={manualProviderOptions}
            />
          </Form.Item>
          <Form.Item
            name="accountRef"
            label="账号"
            rules={[{ required: true, message: '请选择账号' }]}
          >
            <Select disabled={accountScoped} options={manualAccountOptions} placeholder="选择账号" />
          </Form.Item>
          <Form.Item
            name="id"
            label="模型 ID"
            rules={[{ required: true, message: '请输入模型 ID' }]}
          >
            <Input placeholder="例如 gpt-5.6-sol-wm 或 provider-custom-model" autoFocus className="models-mono-input" />
          </Form.Item>
          <Form.Item name="description" label="备注">
            <Input placeholder="可选，用于区分手动补充来源" />
          </Form.Item>
          <Form.Item name="enabled" label="默认启用" valuePropName="checked">
            <Switch />
          </Form.Item>
        </div>
      </ModalForm>
    </PageScaffold>
  );
}

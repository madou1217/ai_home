import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AppstoreOutlined,
  ArrowDownOutlined,
  ArrowUpOutlined,
  BranchesOutlined,
  CheckCircleOutlined,
  ClockCircleOutlined,
  DeleteOutlined,
  EditOutlined,
  ExclamationCircleOutlined,
  FolderOpenOutlined,
  ImportOutlined,
  LinkOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  RobotOutlined,
  SendOutlined,
  SettingOutlined,
  StopOutlined,
  ThunderboltOutlined,
  UnorderedListOutlined
} from '@ant-design/icons';
import {
  Button, Card, Drawer, Empty, Form, Input, InputNumber, Modal,
  Pagination, Progress, Segmented, Select, Space, Switch, Table, Tag, Tooltip, message
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { accountsAPI, modelsAPI, sessionsAPI, sshHostsAPI, workspaceConnectorsAPI } from '@/services/api';
import { useActiveDeviceScope, useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import type { AggregatedProject } from '@/types';
import type { SshWorkspace } from '@/features/ssh-hosts/ssh-hosts-model';
import type { WorkspaceConnector } from '@/features/workspace-connectors/workspace-connectors-model';
import { chatRuntimeProviders } from '@/features/chat-runtime/runtime-provider-registry';
import {
  requirementsAPI,
  type Requirement,
  type RequirementMode,
  type RequirementSnapshot,
  type RequirementStatus,
  type RequirementStep,
  type ServerProfileView,
  type WorkWorkspaceOption
} from './requirements-api';
import styles from './requirements.module.css';
import { RequirementEditConflict } from './requirement-request';
import RequirementDispatchTarget from './requirement-dispatch-target';
import RequirementExecutionDetail, { canEditPlannedSteps, executionStepIndex, hasExecutionEvidence, stepStatusTag } from './requirement-execution-detail';
import RequirementDependencies, { hasReviewedSubmission, needsHistoricalReview, unmetDependencies } from './requirement-dependencies';
import RequirementReviewSubmit from './requirement-review-submit';
import { taskBacklink } from '../markdown-editor/markdown-requirement-source';
import RequirementSourcePublication from './requirement-source-publication';
import { canPublishSource, hasPublishedSource, SourcePublicationReceipt } from './requirement-publication-details';
import RequirementManagementActions, { canArchiveRequirement, requirementDeletionBlock } from './requirement-management-actions';
import RequirementStageConfig, { createStageWorkflow, validateStageWorkflow } from './requirement-stage-config';
import RequirementStageRuns, { RequirementStageSummary } from './requirement-stage-runs';
import { outcomePending, type RequirementStageCatalog, type RequirementWorkflow } from './requirement-stage-types';

type ViewMode = 'kanban' | 'todos' | 'list';
function initialWorkspaceFilter(): string {
  if (typeof window === 'undefined') return 'all';
  return new URLSearchParams(window.location.search).get('workspace') || 'all';
}

const STATUS_LABEL: Record<RequirementStatus, string> = {
  idea: '想法', ready: '待排期', queued: '已领取', running: '执行中', waiting: '等待输入', paused: '已暂停',
  completed: '已完成', review: 'Review', done: '已验收快照', blocked: '受阻', archived: '归档'
};
const STAGE_LABEL: Record<RequirementStatus, string> = { ...STATUS_LABEL, waiting: '等待处理', done: '完成记录' };
const STATUS_TONE: Record<RequirementStatus, string> = {
  idea: 'default', ready: 'blue', queued: 'gold', running: 'processing', waiting: 'orange', paused: 'warning',
  completed: 'cyan', review: 'purple', done: 'success', blocked: 'error', archived: 'default'
};
const MODE_LABEL: Record<RequirementMode, string> = { plan: 'plan', goal: 'goal', loop: 'loop' };
const PRIORITY_LABEL = ['高', '普通', '低'];
const EXECUTION_LABEL: Record<string, string> = { native: '原生账号', relay: 'Relay 固定账号', gateway: '网关池化' };

function executionLabel(value: string): string {
  return EXECUTION_LABEL[value] || (value ? value : '自动选号');
}

function effortFromModel(model: string): string {
  const match = /-(low|medium|high|xhigh)$/.exec(String(model || '').toLowerCase());
  return match ? match[1] : '';
}
type StageFilter = 'overview' | RequirementStatus;

const STAGE_ORDER: RequirementStatus[] = [
  'idea', 'ready', 'queued', 'running', 'waiting', 'paused', 'completed', 'review', 'done', 'blocked', 'archived'
];

const STAGE_GROUP: Record<RequirementStatus, string> = {
  idea: '需求池', ready: '需求池',
  queued: '调度执行', running: '调度执行', waiting: '调度执行', paused: '调度执行',
  completed: '验收交付', review: '验收交付', done: '验收交付', blocked: '验收交付', archived: '历史归档'
};


function canEditRequirementPlan(requirement: Requirement): boolean {
  if (requirement.workflow && (requirement.startedAt || requirement.assignedAt || !['idea', 'ready'].includes(requirement.status))) return false;
  return !requirement.sessionId && !requirement.activeStageRunId && ['idea', 'ready', 'blocked'].includes(requirement.status);
}
function canOpenRequirementReview(requirement: Requirement): boolean {
  return hasExecutionEvidence(requirement) && (!requirement.workflow || (requirement.activeStage === 'review' && requirement.activeStageStatus === 'completed' && requirement.reviewVerdict === 'approve'));
}
function reviewActionLabel(requirement: Requirement) {
  if (requirement.reviewVerdict === 'changes_requested') return '待纠偏';
  if (!hasExecutionEvidence(requirement)) return '缺少执行证据';
  return canOpenRequirementReview(requirement) ? '验收并保存快照' : '等待独立 Review';
}
function dispatchBlock(requirement: Requirement, requirements: Requirement[]) {
  if (requirement.workspaceBlockedBy) return '等待工作区';
  if (requirement.stageAccountIssue) return '等待账号';
  if (!unmetDependencies(requirement, requirements).length) return '';
  return requirement.requirePublishedDependencies ? '等待前置源码' : '等待前置需求';
}
function hasRequirementSteps(requirement: Requirement): boolean {
  return (requirement.steps || []).some((step) => Boolean(step.text?.trim()));
}
function sortRequirements(items: Requirement[]): Requirement[] {
  return [...items].sort((left, right) => {
    if (left.priority !== right.priority) return left.priority - right.priority;
    if (left.position !== right.position) return left.position - right.position;
    return left.createdAt - right.createdAt;
  });
}
function formatTime(value: number): string {
  return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—';
}
function pathLabel(path: string): string {
  const parts = String(path || '').split('/').filter(Boolean);
  return parts[parts.length - 1] || path || '未绑定';
}
function statusTag(requirement: Requirement) {
  const { status, reviewVerdict, workspaceBlockedBy } = requirement;
  if (outcomePending(requirement)) return <Tag color="orange">结果待核对</Tag>;
  if (requirement.stageAccountIssue) return <Tooltip title={requirement.stageAccountIssue}><Tag color="orange">{workspaceBlockedBy ? '等待工作区和账号' : '等待账号'}</Tag></Tooltip>;
  if (workspaceBlockedBy) return <Tag color="default">等待工作区</Tag>;
  if (reviewVerdict === 'changes_requested') return <Tag color="orange">待纠偏</Tag>;
  if (reviewVerdict === 'approve') return <Tag color="purple">{requirement.reviewedAt ? '待存快照' : '待人工验收'}</Tag>;
  return <Tag color={STATUS_TONE[status]}>{STATUS_LABEL[status]}</Tag>;
}
function modeTag(mode: RequirementMode) {
  return <Tag color={mode === 'loop' ? 'magenta' : mode === 'goal' ? 'cyan' : 'geekblue'}>{MODE_LABEL[mode]}</Tag>;
}
function progressOf(requirement: Requirement): number {
  if (requirement.status === 'done') return 100;
  if (requirement.status === 'completed') return Math.max(92, requirement.progress || 0);
  return Math.max(0, Math.min(100, requirement.progress || 0));
}
function stepsDone(requirement: Requirement): number {
  return (requirement.steps || []).filter((step) => step.status === 'done').length;
}

interface RequirementFormValues {
  requirePublishedDependencies?: boolean;
  title: string; description?: string; status?: RequirementStatus; priority?: number;
  workspacePath?: string; mode?: RequirementMode; parallel?: boolean; steps?: Array<{ text?: string }>; dependsOn?: string[];
  workflow?: RequirementWorkflow | null;
}

interface TodoRow {
  key: string;
  requirement: Requirement;
  index: number;
  text: string;
  status: RequirementStep['status'];
}

export default function RequirementsBoard() {
  // The snapshot, open dialogs and their inputs belong to one device.
  return <DeviceRequirementsBoard key={useActiveDeviceScope()} />;
}

function DeviceRequirementsBoard() {
  const { target, isCurrent, confirm } = useDeviceOperationScope();
  const [snapshot, setSnapshot] = useState<RequirementSnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [live, setLive] = useState(false);
  const [view, setView] = useState<ViewMode>('kanban');
  const [stageFilter, setStageFilter] = useState<StageFilter>('overview');
  const [collapsedStages, setCollapsedStages] = useState<Partial<Record<RequirementStatus, boolean>>>({ archived: true });
  const [stagePage, setStagePage] = useState(1);
  const [query, setQuery] = useState('');
  const [workspaceFilter, setWorkspaceFilter] = useState<string>(initialWorkspaceFilter);
  const [detail, setDetail] = useState<Requirement | null>(null);
  const [editorOpen, setEditorOpen] = useState(false);
  const [savingEditor, setSavingEditor] = useState(false);
  const [editConflict, setEditConflict] = useState(false);
  const saving = useRef(false);
  const [stageCatalog, setStageCatalog] = useState<RequirementStageCatalog | null>(null);
  const [editing, setEditing] = useState<Requirement | null>(null);
  const [reviewing, setReviewing] = useState<Requirement | null>(null);
  const [sourcePublishing, setSourcePublishing] = useState<Requirement | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [schedulerOpen, setSchedulerOpen] = useState(false);
  const [busyId, setBusyId] = useState<string>('');
  const [projects, setProjects] = useState<AggregatedProject[]>([]);
  const [sshWorkspaces, setSshWorkspaces] = useState<SshWorkspace[]>([]);
  const [connectorWorkspaces, setConnectorWorkspaces] = useState<WorkspaceConnector[]>([]);
  const [workspacesLoading, setWorkspacesLoading] = useState(false);
  const [schedulerProviders, setSchedulerProviders] = useState<string[]>([]);
  const [schedulerModels, setSchedulerModels] = useState<Record<string, string[]>>({});
  const [schedulerLabels, setSchedulerLabels] = useState<Record<string, Record<string, string>>>({});
  const [schedulerAccounts, setSchedulerAccounts] = useState<Array<{ provider: string; accountRef: string; label: string; status: string }>>([]);
  const [schedulerOptionsLoading, setSchedulerOptionsLoading] = useState(false);
  const [schedulerOptionsError, setSchedulerOptionsError] = useState('');
  const [serverProfiles, setServerProfiles] = useState<ServerProfileView[]>([]);
  const [form] = Form.useForm<RequirementFormValues>();
  const [importForm] = Form.useForm<{ format: string; workspacePath?: string; content: string }>();
  const [schedulerForm] = Form.useForm<{ enabled: boolean; serverProfileId?: string; serverLabel?: string; provider: string; model: string; accountRef?: string; reasoningEffort?: string; serviceTier?: string; maxParallel?: number }>();
  const linkedId = useRef(typeof window === 'undefined' ? null : new URLSearchParams(window.location.search).get('requirement'));
  const detailRef = useRef<string>('');
  const editorWorkspacePath = Form.useWatch('workspacePath', form);
  const editorDependencies = Form.useWatch('dependsOn', form);
  const editorWorkflow = Form.useWatch('workflow', form);
  const schedulerProvider = Form.useWatch('provider', schedulerForm);
  const schedulerModel = Form.useWatch('model', schedulerForm);
  const schedulerAccountRef = Form.useWatch('accountRef', schedulerForm);
  const schedulerServerProfileId = Form.useWatch('serverProfileId', schedulerForm) || '';
  const activeServerProfileId = schedulerOpen ? schedulerServerProfileId : (snapshot?.settings?.serverProfileId || '');

  const applySnapshot = useCallback((next: RequirementSnapshot) => { setSnapshot(next); setError(''); }, []);
  const refresh = useCallback(async (options?: { silent?: boolean }) => {
    if (!isCurrent()) return;
    if (!options?.silent) setLoading(true);
    try {
      const next = await requirementsAPI.load(target);
      if (isCurrent()) applySnapshot(next);
    } catch (loadError) { setError(loadError instanceof Error ? loadError.message : '需求数据加载失败'); }
    finally { setLoading(false); }
  }, [applySnapshot, isCurrent, target]);
  const loadWorkWorkspaces = useCallback(async (serverProfileId = '') => {
    setWorkspacesLoading(true);
    try {
      const [projectList, sshList, connectorList] = await Promise.all([
        sessionsAPI.getAllProjects({ serverProfileId }),
        sshHostsAPI.listWorkspaces({ serverProfileId }),
        workspaceConnectorsAPI.list({ serverProfileId }).catch(() => ({ ok: false, count: 0, workspaces: [] as WorkspaceConnector[] }))
      ]);
      setProjects(Array.isArray(projectList) ? projectList : []);
      setSshWorkspaces(Array.isArray(sshList) ? sshList as SshWorkspace[] : []);
      setConnectorWorkspaces(Array.isArray(connectorList?.workspaces) ? connectorList.workspaces : []);
    } catch { setProjects([]); setSshWorkspaces([]); setConnectorWorkspaces([]); }
    finally { setWorkspacesLoading(false); }
  }, []);

  const loadSchedulerOptions = useCallback(async (serverProfileId = '') => {
    setSchedulerOptionsLoading(true);
    setSchedulerOptionsError('');
    try {
      const [accountResult, catalog] = await Promise.all([
        accountsAPI.list({ serverProfileId }),
        modelsAPI.listCatalog({ serverProfileId })
      ]);
      const supported = new Set(chatRuntimeProviders.providers().map(String));
      const providers = new Set<string>();
      const accounts: Array<{ provider: string; accountRef: string; label: string; status: string }> = [];
      for (const account of accountResult.accounts || []) {
        const provider = String(account.provider || '');
        const accountRef = String(account.accountRef || '');
        if (!provider || !accountRef || !supported.has(provider)) continue;
        if ((account as { gateway?: boolean }).gateway) continue;
        providers.add(provider);
        const record = account as { label?: string; displayName?: string; email?: string; status?: string };
        accounts.push({
          provider,
          accountRef,
          label: record.label || record.displayName || record.email || accountRef,
          status: String(record.status || '')
        });
      }
      setSchedulerProviders(Array.from(providers).sort());
      setSchedulerModels(catalog.models || {});
      setSchedulerLabels(catalog.labels || {});
      setSchedulerAccounts(accounts.sort((left, right) => left.label.localeCompare(right.label)));
      return { providers: Array.from(providers).sort(), models: catalog.models || {}, labels: catalog.labels || {}, accounts };
    } catch (optionError) {
      setSchedulerOptionsError(optionError instanceof Error ? optionError.message : '无法读取可用 Provider / 模型目录');
      setSchedulerProviders([]);
      setSchedulerModels({});
      setSchedulerLabels({});
      setSchedulerAccounts([]);
      return null;
    } finally {
      setSchedulerOptionsLoading(false);
    }
  }, []);

  useEffect(() => { void refresh(); }, [refresh]);
  useEffect(() => {
    const url = new URL(window.location.href);
    if (workspaceFilter === 'all') url.searchParams.delete('workspace');
    else url.searchParams.set('workspace', workspaceFilter);
    window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
  }, [workspaceFilter]);
  useEffect(() => {
    const onPopState = () => setWorkspaceFilter(initialWorkspaceFilter());
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);
  useEffect(() => {
    void requirementsAPI.listServers().then(setServerProfiles).catch(() => setServerProfiles([]));
  }, []);
  useEffect(() => { void loadWorkWorkspaces(activeServerProfileId); }, [activeServerProfileId, loadWorkWorkspaces]);
  useEffect(() => {
    const source = requirementsAPI.watch({
      onSnapshot: (next) => { if (isCurrent()) { applySnapshot(next); setLive(true); } },
      onConnected: () => setLive(true),
      onError: () => setLive(false)
    }, target);
    return () => source.close();
  }, [applySnapshot, isCurrent, target]);
  useEffect(() => {
    const onFocus = () => {
      void refresh({ silent: true }); void loadWorkWorkspaces(activeServerProfileId);
    };
    window.addEventListener('focus', onFocus);
    document.addEventListener('visibilitychange', onFocus);
    return () => { window.removeEventListener('focus', onFocus); document.removeEventListener('visibilitychange', onFocus); };
  }, [loadWorkWorkspaces, refresh]);
  useEffect(() => {
    if (!snapshot || !detail) return;
    const found = snapshot.requirements.find((item) => item.id === detail.id);
    if (found) setDetail(found);
  }, [snapshot, detail?.id]);

  const requirements = snapshot?.requirements || [];
  const currentEdit = editing && requirements.find(item => item.id === editing.id);
  const staleEdit = editing && (editConflict || !currentEdit || currentEdit.updatedAt !== editing.updatedAt || !canEditRequirementPlan(currentEdit));
  const scheduler = snapshot?.scheduler;

  const workWorkspaces = useMemo<WorkWorkspaceOption[]>(() => {
    const map = new Map<string, WorkWorkspaceOption>();
    for (const project of projects) {
      if (!project.path) continue;
      map.set(project.path, { path: project.path, label: project.name || pathLabel(project.path), kind: 'local', detail: project.path });
    }
    for (const workspace of sshWorkspaces) {
      if (!workspace.projectPath) continue;
      map.set(workspace.projectPath, { path: workspace.projectPath, label: `远程 · ${workspace.label || pathLabel(workspace.projectPath)}`, kind: 'ssh', detail: workspace.remoteRoot || workspace.projectPath });
    }
    for (const workspace of connectorWorkspaces) {
      if (!workspace.shadowPath) continue;
      const state = workspace.state === 'online' ? '在线' : workspace.state === 'revoked' ? '已撤销' : '离线';
      map.set(workspace.shadowPath, {
        path: workspace.shadowPath,
        label: `本地工作区 · ${workspace.label || workspace.id}`,
        kind: 'connector',
        detail: [workspace.rootLabel, state].filter(Boolean).join(' · ')
      });
    }
    for (const requirement of requirements) {
      if (!requirement.workspacePath || map.has(requirement.workspacePath)) continue;
      const kind = requirement.workspaceKind === 'ssh' ? 'ssh' : requirement.workspaceKind === 'connector' ? 'connector' : 'local';
      map.set(requirement.workspacePath, { path: requirement.workspacePath, label: requirement.workspaceLabel || pathLabel(requirement.workspacePath), kind, detail: requirement.workspacePath });
    }
    return Array.from(map.values()).sort((left, right) => left.label.localeCompare(right.label));
  }, [projects, requirements, sshWorkspaces, connectorWorkspaces]);

  const workspaceOption = useCallback((path: string) => workWorkspaces.find((workspace) => workspace.path === path), [workWorkspaces]);
  const stageUnsupportedReason = activeServerProfileId
    ? '阶段模型流程目前只支持当前 AI Home 本机的 native Codex，不支持远程执行 Server。'
    : editorWorkspacePath && workspaceOption(editorWorkspacePath)?.kind !== 'local'
      ? '阶段模型流程目前只支持本地项目，不支持 SSH 或 Connector 工作区。'
      : '';
  const workspaceDetail = useCallback((requirement: Requirement) => (
    workspaceOption(requirement.workspacePath)?.detail || requirement.workspacePath
  ), [workspaceOption]);
  const workspaceName = useCallback((requirement: Requirement) => {
    const option = workspaceOption(requirement.workspacePath);
    if (option) return option.label;
    if (requirement.workspaceLabel) return requirement.workspaceLabel;
    return requirement.workspacePath ? pathLabel(requirement.workspacePath) : '未绑定 Work 工作区';
  }, [workspaceOption]);
  const workspaceOptions = useMemo(() => {
    const options = [{ label: '全部工作区', value: 'all' }];
    for (const workspace of workWorkspaces) {
      const suffix = workspace.kind === 'ssh' ? ' · SSH' : workspace.kind === 'connector' ? ' · 本地工作区' : '';
      options.push({ label: `${workspace.label}${suffix}`, value: workspace.path });
    }
    return options;
  }, [workWorkspaces]);
  const requirementWorkspaceOptions = useMemo(() => workWorkspaces.map((workspace) => {
    const suffix = workspace.kind === 'ssh' ? ' · 远程' : workspace.kind === 'connector' ? ' · 本地工作区' : '';
    return {
      label: `${workspace.label}${suffix} · ${workspace.detail || workspace.path}`,
      value: workspace.path
    };
  }), [workWorkspaces]);
  const dependencyOptions = useMemo(() => requirements
    .filter((item) => item.id !== editing?.id && item.workspacePath === editorWorkspacePath && item.status !== 'archived')
    .map((item) => ({ label: item.title + ' · ' + (needsHistoricalReview(item) ? '历史待复核' : hasReviewedSubmission(item) ? '已验收快照' : outcomePending(item) ? '结果待核对' : STATUS_LABEL[item.status]), value: item.id })),
  [requirements, editing?.id, editorWorkspacePath]);
  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return sortRequirements(requirements).filter((item) => {
      if (workspaceFilter !== 'all' && item.workspacePath !== workspaceFilter) return false;
      if (!needle) return true;
      return `${item.title} ${item.description} ${workspaceName(item)} ${item.workspacePath}`.toLowerCase().includes(needle);
    });
  }, [requirements, query, workspaceFilter, workspaceName]);
  const visibleRequirements = useMemo(() => (
    stageFilter === 'overview' ? filtered.filter((item) => item.status !== 'archived') : filtered.filter((item) => item.status === stageFilter)
  ), [filtered, stageFilter]);
  const workspaceSummary = useMemo(() => {
    const items = requirements.filter((item) => item.status !== 'archived' && (workspaceFilter === 'all' || item.workspacePath === workspaceFilter));
    return {
      total: items.length,
      active: items.filter((item) => !outcomePending(item) && ['queued', 'running', 'waiting', 'paused'].includes(item.status)).length,
      held: items.filter(outcomePending).length,
      review: items.filter((item) => item.status === 'review' || item.status === 'completed').length,
      done: items.filter(hasReviewedSubmission).length,
      source: items.filter(hasPublishedSource).length,
      historical: items.filter(needsHistoricalReview).length,
      blocked: items.filter((item) => item.status === 'blocked').length
    };
  }, [requirements, workspaceFilter]);
  const todoRows = useMemo<TodoRow[]>(() => {
    const rows: TodoRow[] = [];
    for (const requirement of visibleRequirements) {
      if (requirement.steps?.length) {
        requirement.steps.forEach((step, index) => rows.push({ key: `${requirement.id}:${index}`, requirement, index, text: step.text, status: step.status }));
      } else {
        rows.push({ key: `${requirement.id}:requirement`, requirement, index: -1, text: requirement.title, status: requirement.status === 'done' ? 'done' : requirement.status === 'running' ? 'running' : 'pending' });
      }
    }
    return rows;
  }, [visibleRequirements]);

  const stageCounts = useMemo<Record<RequirementStatus, number>>(() => {
    const result = Object.fromEntries(STAGE_ORDER.map((status) => [status, 0])) as Record<RequirementStatus, number>;
    for (const item of filtered) result[item.status] = (result[item.status] || 0) + 1;
    return result;
  }, [filtered]);

  const counts = useMemo(() => ({
    idea: stageCounts.idea,
    ready: stageCounts.ready,
    running: stageCounts.queued + stageCounts.running + filtered.filter((item) => item.status === 'waiting' && !outcomePending(item)).length,
    held: filtered.filter(outcomePending).length,
    paused: stageCounts.paused,
    completed: stageCounts.completed,
    review: stageCounts.review,
    done: filtered.filter(hasReviewedSubmission).length
  }), [stageCounts, filtered]);

  const activeStage = useMemo<RequirementStatus>(() => {
    if (stageFilter !== 'overview') return stageFilter;
    return STAGE_ORDER.find((status) => stageCounts[status] > 0) || 'idea';
  }, [stageCounts, stageFilter]);

  const stageItems = useMemo(() => (
    filtered.filter((item) => item.status === activeStage)
  ), [activeStage, filtered]);
  const stagePageSize = 8;
  const stagePageItems = useMemo(() => {
    const start = (stagePage - 1) * stagePageSize;
    return stageItems.slice(start, start + stagePageSize);
  }, [stageItems, stagePage]);
  useEffect(() => { setStagePage(1); }, [activeStage, stageFilter, query, workspaceFilter]);
  useEffect(() => { setStagePage((page) => Math.min(page, Math.max(1, Math.ceil(stageItems.length / stagePageSize)))); }, [stageItems.length]);

  const schedulerProviderOptions = useMemo(() => {
    const providers = new Set(schedulerProviders);
    const current = snapshot?.settings?.provider;
    if (current) providers.add(current);
    return Array.from(providers).sort().map((provider) => ({ label: provider, value: provider }));
  }, [schedulerProviders, snapshot?.settings?.provider]);

  const schedulerServerOptions = useMemo(() => {
    const currentOrigin = typeof window !== 'undefined' ? window.location.origin : '';
    const remoteProfiles = serverProfiles.filter((profile) => {
      try { return new URL(profile.endpoint).origin !== currentOrigin; } catch { return true; }
    });
    return [
      { label: '本地（当前 Server）', value: '' },
      ...remoteProfiles.map((profile) => ({
        label: `${profile.label} · ${profile.endpoint}`,
        value: profile.id
      }))
    ];
  }, [serverProfiles]);

  const schedulerModelOptions = useMemo(() => {
    const provider = String(schedulerProvider || '');
    const models = new Set(schedulerModels[provider] || []);
    const current = snapshot?.settings?.model;
    if (provider && provider === snapshot?.settings?.provider && current) models.add(current);
    return Array.from(models).sort().map((model) => ({
      label: schedulerLabels[provider]?.[model] || model,
      value: model
    }));
  }, [schedulerLabels, schedulerModels, schedulerProvider, snapshot?.settings?.model, snapshot?.settings?.provider]);

  const derivedSchedulerEffort = effortFromModel(String(schedulerModel || ''));
  const schedulerIndependentEffort = schedulerProvider === 'codex';
  const schedulerEffortDisabled = Boolean(derivedSchedulerEffort) || schedulerProvider === 'agy' || !schedulerIndependentEffort;
  const schedulerEffortOptions = useMemo(() => {
    if (derivedSchedulerEffort) return [{ label: `${derivedSchedulerEffort}（由模型决定）`, value: derivedSchedulerEffort }];
    if (!schedulerIndependentEffort) return [{ label: schedulerProvider === 'agy' ? '默认（由模型变体决定）' : '默认（由 Provider 决定）', value: '' }];
    return ['low', 'medium', 'high', 'xhigh', 'max'].map((effort) => ({ label: effort, value: effort }));
  }, [derivedSchedulerEffort, schedulerIndependentEffort, schedulerProvider]);

  const schedulerAccountOptions = useMemo(() => {
    const options: Array<{ label: string; value: string }> = [{ label: '自动选号（推荐）', value: '' }];
    if (schedulerProvider === 'codex') {
      options.push({ label: '网关池化（Codex Work 推荐）', value: 'gateway' });
    }
    let hasCurrent = schedulerAccountRef === 'gateway';
    for (const account of schedulerAccounts) {
      if (account.provider !== schedulerProvider) continue;
      if (account.accountRef === schedulerAccountRef) hasCurrent = true;
      options.push({
        label: `${account.label}${account.status ? ` · ${account.status}` : ''}`,
        value: account.accountRef
      });
    }
    if (schedulerAccountRef && !hasCurrent) {
      options.push({ label: `${schedulerAccountRef}（当前配置）`, value: schedulerAccountRef });
    }
    return options;
  }, [schedulerAccountRef, schedulerAccounts, schedulerProvider]);

  const schedulerProviderAvailable = schedulerOptionsLoading || !schedulerProvider
    ? true
    : schedulerProviders.includes(schedulerProvider);

  function effectiveSchedulerEffort(provider: string | undefined, model: string, fallback?: string): string {
    const derived = effortFromModel(model);
    if (derived) return derived;
    if (provider !== 'codex') return '';
    return fallback || 'xhigh';
  }

  function handleSchedulerProviderChange(provider: string): void {
    const firstModel = (schedulerModels[provider] || [])[0] || '';
    schedulerForm.setFieldsValue({
      provider,
      model: firstModel,
      reasoningEffort: effectiveSchedulerEffort(provider, firstModel, ''),
      accountRef: ''
    });
  }

  function handleSchedulerModelChange(model: string): void {
    schedulerForm.setFieldsValue({
      model,
      reasoningEffort: effectiveSchedulerEffort(schedulerProvider, model, schedulerForm.getFieldValue('reasoningEffort'))
    });
  }

  function openDetail(requirement: Requirement) { detailRef.current = requirement.id; setDetail(requirement); }
  useEffect(() => {
    if (!snapshot || !linkedId.current) return;
    const found = snapshot.requirements.find(item => item.id === linkedId.current);
    linkedId.current = null;
    if (found) openDetail(found);
    else message.info('当前服务中找不到这条需求');
  }, [snapshot]);
  const todoHref = detail && taskBacklink(detail.source, detail.id);
  function closeDetail() {
    setDetail(null); detailRef.current = '';
    const url = new URL(window.location.href);
    if (url.searchParams.has('requirement')) {
      url.searchParams.delete('requirement');
      window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
    }
  }
  async function onExecutionChanged(updated: Requirement) {
    detailRef.current = updated.id;
    setDetail(updated);
    await refresh({ silent: true });
  }
  function openSourcePublication(requirement: Requirement) {
    const current = requirements.find((item) => item.id === requirement.id) || requirement;
    if (!canPublishSource(current)) { message.warning('此需求尚无完整且匹配的 Review 验收凭证'); return; }
    setSourcePublishing(current);
  }
  function openCreate() {
    setStageCatalog(null);
    setEditing(null); form.resetFields();
    form.setFieldsValue({ status: 'idea', priority: 1, mode: 'plan', parallel: false, workspacePath: workspaceFilter === 'all' ? undefined : workspaceFilter, steps: [], dependsOn: [], workflow: createStageWorkflow(snapshot?.settings) });
    setEditorOpen(true);
  }
  function openHistoricalReview(requirement: Requirement) {
    setStageCatalog(null);
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({
      title: ('复核 · ' + requirement.title).slice(0, 200),
      description: '来源需求 ID：' + requirement.id + '\n历史提交记录：' + (requirement.commitSha || '无') + '\n\n请重新核实来源需求的目标、实际改动与验证证据，记录本次复核结果及遗留风险。历史完成标记不代表本轮已验收。\n\n原需求说明：\n' + (requirement.description || requirement.title),
      status: 'idea', priority: requirement.priority, workspacePath: requirement.workspacePath || undefined,
      mode: 'plan', parallel: false, dependsOn: [], workflow: createStageWorkflow(snapshot?.settings),
      steps: requirement.steps?.map((step) => ({ text: step.text })) || []
    });
    setEditorOpen(true);
  }
  function openEdit(requirement: Requirement) {
    setEditConflict(false);
    setStageCatalog(null);
    setEditing(requirement);
    form.resetFields();
    form.setFieldsValue({
      title: requirement.title, description: requirement.description, status: requirement.status,
      priority: requirement.priority, workspacePath: requirement.workspacePath || undefined,
      mode: requirement.mode, parallel: requirement.parallel, dependsOn: requirement.dependsOn || [], workflow: requirement.workflow || null,
      requirePublishedDependencies: Boolean(requirement.requirePublishedDependencies),
      steps: requirement.steps?.map((step) => ({ text: step.text })) || []
    });
    setEditorOpen(true);
  }
  function selectedWorkWorkspace(path?: string): WorkWorkspaceOption | undefined {
    if (!path) return undefined;
    return workspaceOption(path) || { path, label: pathLabel(path), kind: 'local', detail: path };
  }

  async function submitEditor() {
    if (!isCurrent() || saving.current || staleEdit) return;
    saving.current = true;
    setSavingEditor(true);
    try {
      const values = await form.validateFields();
      if (!isCurrent()) return;
      if ((values.status || (editing?.status ?? 'idea')) === 'ready' && !values.workspacePath) {
        message.warning('进入排期前必须在 Work 中选择工作区'); return;
      }
      const workspace = selectedWorkWorkspace(values.workspacePath);
      const sourceGate = values.requirePublishedDependencies || editing?.requirePublishedDependencies
        ? { requirePublishedDependencies: Boolean(values.requirePublishedDependencies) } : {};
      const steps: RequirementStep[] = (values.steps || []).map((step) => String(step?.text || '').trim()).filter(Boolean).map((text, index) => {
        const existing = editing?.steps?.[index];
        return existing?.text === text ? { ...existing } : { text, status: 'pending' as const };
      });
      if (editing) {
        // Rebinding an account must not re-save steps, gates or a resolved
        // workspace label. The server treats their presence as an edit.
        const workflowOnly = values.workflow && values.title === editing.title && (values.description || '') === editing.description
          && values.priority === editing.priority && values.mode === editing.mode && Boolean(values.parallel) === editing.parallel
          && (values.workspacePath || '') === editing.workspacePath && Boolean(values.requirePublishedDependencies) === Boolean(editing.requirePublishedDependencies)
          && JSON.stringify(values.dependsOn || []) === JSON.stringify(editing.dependsOn || [])
          && JSON.stringify(steps) === JSON.stringify(editing.steps || []);
        const updated = await requirementsAPI.update(editing, workflowOnly ? { workflow: values.workflow } : {
          ...sourceGate,
          title: values.title, description: values.description || '', priority: values.priority ?? 1,
          workspacePath: workspace?.path || '', workspaceLabel: workspace?.label || '', workspaceKind: workspace?.kind || '',
          mode: values.mode || 'plan', parallel: Boolean(values.parallel), steps, dependsOn: values.dependsOn || [], workflow: values.workflow || null
        }, target);
        if (!isCurrent()) return;
        setDetail(updated); message.success('需求已更新');
      } else {
        await requirementsAPI.create({
          ...sourceGate,
          title: values.title, description: values.description || '', status: values.status || 'idea', priority: values.priority ?? 1,
          workspacePath: workspace?.path || '', workspaceLabel: workspace?.label || '', workspaceKind: workspace?.kind || '',
          mode: values.mode || 'plan', parallel: Boolean(values.parallel), steps, dependsOn: values.dependsOn || [], workflow: values.workflow || null
        }, target);
        if (!isCurrent()) return;
        message.success('需求已创建');
      }
      setEditorOpen(false); await refresh({ silent: true });
    } catch (submitError) {
      if (!isCurrent()) return;
      if (editing && submitError instanceof RequirementEditConflict) {
        setEditConflict(true);
        await refresh({ silent: true });
      } else if (submitError instanceof Error) message.error(submitError.message);
    } finally {
      saving.current = false;
      setSavingEditor(false);
    }
  }

  async function mutate(requirement: Requirement, action: 'confirm' | 'refine' | 'dispatch' | 'cancel' | 'pause' | 'resume' | 'review' | 'submit' | 'archive' | 'delete') {
    if (!isCurrent()) return;
    if (requirement.workflow && ['confirm', 'dispatch'].includes(action) && !hasRequirementSteps(requirement)) {
      if (canEditRequirementPlan(requirement)) {
        openEdit(requirement);
        form.setFields([{ name: ['steps'], errors: ['阶段流程进入排期前，至少填写一条明确的验收步骤。'] }]);
      }
      message.warning('请先补充验收步骤；Plan 会基于既定验收要求制定实施方案。'); return;
    }
    if (requirement.workflow && ['refine', 'cancel', 'pause', 'resume', 'review'].includes(action)) {
      openDetail(requirement); message.info('请使用详情中的具体阶段操作，独立 Review 由流程自动推进。'); return;
    }
    if (action === 'archive') {
      const current = requirements.find((item) => item.id === requirement.id) || requirement;
      if (!canArchiveRequirement(current)) { message.warning('活动任务需要先取消执行，才能归档'); return; }
      setBusyId(requirement.id);
      try {
        const updated = await requirementsAPI.update(requirement, { status: 'archived' }, target);
        if (detail?.id === requirement.id) setDetail(updated);
        message.success('需求已归档');
        await refresh({ silent: true });
      } catch (archiveError) { message.error(archiveError instanceof Error ? archiveError.message : '归档失败'); }
      finally { setBusyId(''); }
      return;
    }
    if (action === 'delete') {
      const current = requirements.find((item) => item.id === requirement.id) || requirement;
      const reason = requirementDeletionBlock(current, requirements);
      if (reason) { message.warning(reason); return; }
      setBusyId(requirement.id);
      try {
        // A legacy server ignores DELETE query parameters. Never send it an unconditional deletion.
        if (!snapshot?.supportsVersionedEdits) { message.warning('请先升级需求服务以支持版本校验'); return; }
        await requirementsAPI.remove(requirement, target);
        if (detail?.id === requirement.id) closeDetail();
        message.success('需求已删除'); await refresh({ silent: true });
      } catch (deleteError) { message.error(deleteError instanceof Error ? deleteError.message : '删除失败'); }
      finally { setBusyId(''); }
      return;
    }
    if ((action === 'review' || action === 'submit') && !hasExecutionEvidence(requirement)) {
      message.warning('缺少完整的真实执行证据，请查看步骤输出并通过纠偏补齐'); return;
    }
    if (action === 'submit') {
      if (!canOpenRequirementReview(requirement)) { message.warning('请等待当前候选的独立 Review 完成后，再核对并验收。'); return; }
      setReviewing(requirement);
      return;
    }
    setBusyId(requirement.id);
    try {
      const workspace = selectedWorkWorkspace(requirement.workspacePath);
      if ((action === 'confirm' || action === 'refine' || action === 'dispatch') && !workspace) {
        message.warning('请先在编辑里选择 AI 会话 → Work 中的工作区'); return;
      }
      if (action === 'confirm') { await requirementsAPI.update(requirement, { status: 'ready' }, target); message.success('已确认进入排期'); }
      else if (action === 'refine') {
        message.loading({ content: 'AI 正在拆解需求…', key: 'refine', duration: 0 });
        await requirementsAPI.refine(requirement, workspace, target);
        if (!isCurrent()) { message.destroy('refine'); return; }
        message.success({ content: '需求已拆解', key: 'refine' });
      } else if (action === 'dispatch') {
        if (!snapshot) return;
        const result = await requirementsAPI.dispatch(requirement, snapshot, target);
        if (!isCurrent()) return;
        if (outcomePending(result) || result.status === 'blocked') message.warning('请在详情中核对派发结果，勿重复启动。');
        else message.success(requirement.workflow ? '已领取阶段任务' : '已派发给执行会话');
      } else if (action === 'cancel') { await requirementsAPI.cancel(requirement.id); message.success('已取消执行'); }
      else if (action === 'pause') { await requirementsAPI.pause(requirement.id); message.success('需求已暂停'); }
      else if (action === 'resume') { await requirementsAPI.resume(requirement.id); message.success('需求已继续'); }
      else if (action === 'review') { await requirementsAPI.update(requirement, { status: 'review' }, target); message.success('已进入 Review'); }
      await refresh({ silent: true });
    } catch (actionError) {
      if (action === 'refine') message.destroy('refine');
      if (!isCurrent()) return;
      message.error(actionError instanceof Error ? actionError.message : '操作失败');
      if (action === 'dispatch') await refresh({ silent: true });
    } finally { setBusyId(''); }
  }

  async function toggleStep(requirement: Requirement, index: number) {
    if (!isCurrent() || !canEditPlannedSteps(requirement)) return;
    const steps = requirement.steps.map((step, stepIndex) => stepIndex === index
      ? { ...step, status: step.status === 'done' ? 'pending' as const : 'done' as const } : step);
    try { await requirementsAPI.update(requirement, { steps }, target); await refresh({ silent: true }); }
    catch (stepError) { message.error(stepError instanceof Error ? stepError.message : '步骤更新失败'); }
  }
  async function runScheduler() {
    try { await requirementsAPI.runScheduler(); message.success('调度器已执行一轮'); await refresh({ silent: true }); }
    catch (runError) { message.error(runError instanceof Error ? runError.message : '调度失败'); }
  }
  async function toggleScheduler(enabled: boolean) {
    try { await requirementsAPI.updateScheduler({ ...(snapshot?.settings || {}), enabled }); message.success(enabled ? '调度器已启用' : '调度器已暂停'); await refresh({ silent: true }); }
    catch (toggleError) { message.error(toggleError instanceof Error ? toggleError.message : '调度器设置失败'); }
  }
  function handleSchedulerServerChange(serverProfileId?: string) {
    const selected = serverProfiles.find((profile) => profile.id === serverProfileId);
    schedulerForm.setFieldsValue({
      serverLabel: selected?.label || '',
      provider: undefined,
      model: undefined,
      accountRef: '',
      reasoningEffort: ''
    });
    void loadSchedulerOptions(serverProfileId || '');
    void loadWorkWorkspaces(serverProfileId || '');
  }
  function openSchedulerSettings() {
    const settings = snapshot?.settings;
    const provider = settings?.provider || '';
    const model = settings?.model || '';
    schedulerForm.setFieldsValue({
      enabled: settings?.enabled ?? true,
      serverProfileId: settings?.serverProfileId || '',
      serverLabel: settings?.serverLabel || '',
      provider: provider || undefined,
      model: model || undefined,
      accountRef: settings?.accountRef || '',
      reasoningEffort: effectiveSchedulerEffort(provider, model, settings?.reasoningEffort || ''),
      serviceTier: settings?.serviceTier || '',
      maxParallel: settings?.maxParallel || 2
    });
    setSchedulerOpen(true);
    void loadSchedulerOptions(settings?.serverProfileId || '').then((options) => {
      if (!options) return;
      const currentProvider = String(schedulerForm.getFieldValue('provider') || '');
      const currentModel = String(schedulerForm.getFieldValue('model') || '');
      if (currentProvider) {
        if (!currentModel) {
          const nextModel = (options.models[currentProvider] || [])[0] || '';
          schedulerForm.setFieldsValue({
            model: nextModel || undefined,
            reasoningEffort: effectiveSchedulerEffort(currentProvider, nextModel, '')
          });
        }
        return;
      }
      const nextProvider = options.providers[0] || '';
      const nextModel = (options.models[nextProvider] || [])[0] || '';
      schedulerForm.setFieldsValue({
        provider: nextProvider || undefined,
        model: nextModel || undefined,
        reasoningEffort: effectiveSchedulerEffort(nextProvider, nextModel, '')
      });
    });
  }
  async function saveSchedulerSettings() {
    try {
      const values = await schedulerForm.validateFields();
      const selected = serverProfiles.find((profile) => profile.id === values.serverProfileId);
      await requirementsAPI.updateScheduler({ ...values, serviceTier: values.provider === 'codex' ? values.serviceTier || '' : '', serverLabel: selected?.label || '' });
      setSchedulerOpen(false);
      message.success('调度器配置已保存');
      await refresh({ silent: true });
      void loadWorkWorkspaces(values.serverProfileId || '');
    } catch (saveError) { if (saveError instanceof Error) message.error(saveError.message); }
  }
  async function submitImport() {
    try {
      const values = await importForm.validateFields();
      const workspace = selectedWorkWorkspace(values.workspacePath);
      const result = await requirementsAPI.import({ format: values.format, content: values.content, workspacePath: workspace?.path, workspaceLabel: workspace?.label, workspaceKind: workspace?.kind });
      const staged = result.requirements.filter((item) => item.workflow && item.status === 'idea').length;
      message.success(`已导入 ${result.count} 条需求；${staged ? `${staged} 条阶段需求待确认，请核对账号、指令和工作区后排期` : '来源完成标记需重新验收'}`);
      setImportOpen(false); importForm.resetFields(); await refresh({ silent: true });
    } catch (submitError) { if (submitError instanceof Error) message.error(submitError.message); }
  }
  async function moveRequirement(requirement: Requirement, direction: -1 | 1) {
    const ordered = sortRequirements(requirements);
    const index = ordered.findIndex((item) => item.id === requirement.id);
    const target = index + direction;
    if (index < 0 || target < 0 || target >= ordered.length) return;
    const next = [...ordered];
    const [moved] = next.splice(index, 1);
    next.splice(target, 0, moved);
    try { applySnapshot(await requirementsAPI.reorder(next.map((item) => item.id))); }
    catch (moveError) { message.error(moveError instanceof Error ? moveError.message : '排序失败'); }
  }

  const todoColumns: ColumnsType<TodoRow> = [
    { title: '待办', key: 'todo', render: (_value, row) => (
      <button type="button" className={styles.titleLink} onClick={() => openDetail(row.requirement)}>
        <span>{row.text}</span><span className={styles.titleMeta}>{row.requirement.title}</span>
      </button>
    ) },
    { title: '状态', key: 'status', width: 110, render: (_value, row) => row.index < 0 ? needsHistoricalReview(row.requirement) ? <Tag color="orange">待复核</Tag> : statusTag(row.requirement) : stepStatusTag(row.requirement, row.requirement.steps[row.index]) },
    { title: '需求流转', key: 'requirementStatus', width: 110, render: (_value, row) => needsHistoricalReview(row.requirement) ? <Tag color="orange">历史记录 · 待复核</Tag> : statusTag(row.requirement) },
    { title: '操作', key: 'action', width: 140, render: (_value, row) => row.index < 0 || !canEditPlannedSteps(row.requirement) ? <Button size="small" onClick={() => openDetail(row.requirement)}>查看详情</Button> : <Button size="small" icon={<CheckCircleOutlined />} onClick={() => void toggleStep(row.requirement, row.index)}>{row.status === 'done' ? '撤销完成' : '标记完成'}</Button> }
  ];

  const columns: ColumnsType<Requirement> = [
    { title: '需求', dataIndex: 'title', key: 'title', render: (_value, record) => (
      <button type="button" className={styles.titleLink} onClick={() => openDetail(record)}>
        <span>{record.title}</span><span className={styles.titleMeta}>{workspaceName(record)} · {record.parallel ? '可并行' : '顺序'}</span>
        <RequirementStageSummary requirement={record} />
      </button>
    ) },
    { title: '状态', dataIndex: 'status', key: 'status', width: 110, render: (_value, record) => needsHistoricalReview(record) ? <Tag color="orange">历史记录 · 待复核</Tag> : statusTag(record) },
    { title: '优先级', dataIndex: 'priority', key: 'priority', width: 90, render: (priority: number) => <Tag color={priority === 0 ? 'red' : priority === 1 ? 'default' : 'blue'}>{PRIORITY_LABEL[priority] || '普通'}</Tag> },
    { title: '模式', dataIndex: 'mode', key: 'mode', width: 90, render: (mode: RequirementMode) => modeTag(mode) },
    { title: '进度', dataIndex: 'progress', key: 'progress', width: 180, render: (_value, record) => (
      <div className={styles.progressCell}><Progress percent={progressOf(record)} size="small" showInfo={false} status={record.status === 'blocked' ? 'exception' : undefined} /><span>{record.currentAction || record.progressNote || `${progressOf(record)}%`}</span></div>
    ) },
    { title: '步骤', key: 'steps', width: 90, render: (_value, record) => `${stepsDone(record)}/${record.steps?.length || 0}` },
    { title: '操作', key: 'actions', width: 190, render: (_value, record) => (
      <Space size={4} wrap>
        <Button size="small" icon={<ArrowUpOutlined />} onClick={() => void moveRequirement(record, -1)} />
        <Button size="small" icon={<ArrowDownOutlined />} onClick={() => void moveRequirement(record, 1)} />
        {canEditRequirementPlan(record) ? <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(record)} /> : null}
        {renderManagementActions(record)}
      </Space>
    ) }
  ];

  function renderManagementActions(requirement: Requirement) {
    return <RequirementManagementActions requirement={requirement} requirements={requirements} busy={busyId === requirement.id}
      onArchive={() => mutate(requirement, 'archive')} onDelete={() => mutate(requirement, 'delete')} />;
  }

  function renderDispatch(requirement: Requirement, compact = false) {
    if (requirement.status !== 'ready' || requirement.sessionId || requirement.activeStageRunId) return null;
    const blocked = dispatchBlock(requirement, requirements) || (!snapshot?.supportsVersionedDispatch ? '需升级需求服务' : '');
    const label = blocked || (requirement.workflow ? '启动 Plan' : '立即执行');
    const reason = [requirement.workspaceBlockedBy && requirement.currentAction, requirement.stageAccountIssue].filter(Boolean).join('；');
    return <Tooltip title={reason || label}>
      <Button size="small" type="primary" icon={<PlayCircleOutlined />} aria-label={label} loading={busyId === requirement.id}
        disabled={Boolean(blocked)} onClick={() => {
          if (blocked || !snapshot) return;
          // The dialog and the request must use the same render, even across watch updates.
          confirm({
            title: '核对执行目标', width: 540, okText: label, cancelText: '取消',
            content: <RequirementDispatchTarget item={requirement} settings={snapshot.settings} target={target} />,
            onOk: () => mutate(requirement, 'dispatch')
          });
        }}>{compact ? null : label}</Button>
    </Tooltip>;
  }

  function renderReview(requirement: Requirement) {
    if (requirement.status !== 'review') return null;
    const enabled = canOpenRequirementReview(requirement);
    return <Tooltip title={enabled ? '核对当前候选的 Review 后保存验收快照' : requirement.nextAction}>
      <Button size="small" type="primary" icon={<SendOutlined />} loading={busyId === requirement.id}
        disabled={!enabled} onClick={() => void mutate(requirement, 'submit')}>{reviewActionLabel(requirement)}</Button>
    </Tooltip>;
  }

  function renderCard(requirement: Requirement) {
    const stepIndex = executionStepIndex(requirement);
    const isBusy = busyId === requirement.id;
    const isActive = ['queued', 'running', 'waiting'].includes(requirement.status);
    const isPaused = requirement.status === 'paused';
    return (
      <article key={requirement.id} className={styles.card} data-status={requirement.status} onClick={() => openDetail(requirement)} role="button" tabIndex={0}
        onKeyDown={(event) => { if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); openDetail(requirement); } }}>
        <div className={styles.cardHead}>
          <span className={styles.priorityDot} data-priority={requirement.priority} />
          <h3>{requirement.title}</h3>
          <span className={styles.cardStatus}>{needsHistoricalReview(requirement) ? <Tag color="orange">历史记录 · 待复核</Tag> : statusTag(requirement)}</span>
        </div>
        {requirement.description ? <p className={styles.cardDescription}>{requirement.description}</p> : null}
        <RequirementStageSummary requirement={requirement} />
        {stepIndex >= 0 ? <div className={styles.cardCurrentStep}>步骤 {stepIndex + 1} · {requirement.steps[stepIndex].text}</div> : null}
        {requirement.currentAction ? <p className={styles.cardCurrentAction}>{requirement.currentAction}</p> : null}
        <div className={styles.cardMeta}>
          <Tag icon={<FolderOpenOutlined />}>{workspaceName(requirement)}</Tag>
          {modeTag(requirement.mode)}
          {hasPublishedSource(requirement) ? <Tag color="blue">源码分支已创建</Tag> : null}
          {requirement.parallel ? <Tag color="green">并行</Tag> : null}
          {requirement.refinedAt ? <Tag color="purple">AI 已优化</Tag> : null}
          {requirement.steps?.length ? <span className={styles.cardSteps}>{stepsDone(requirement)}/{requirement.steps.length} 步</span> : null}
          {requirement.dependsOn?.length ? <Tag color={unmetDependencies(requirement, requirements).length ? 'orange' : 'green'}>前置 {requirement.dependsOn.length - unmetDependencies(requirement, requirements).length}/{requirement.dependsOn.length}</Tag> : null}
        </div>
        {requirement.assignedAt && !requirement.workflow ? (
          <div className={styles.cardAssignment} title={`harness: ${requirement.assignedHarness || requirement.assignedProvider}`}>
            <span className={styles.assignmentArrow}>→</span>
            <Tag color="purple">{requirement.assignedServerLabel || '本地'}</Tag>
            <Tag color="geekblue">{requirement.assignedProvider || '—'}</Tag>
            <Tag>{requirement.assignedModel || '—'}</Tag>
            <Tag color="cyan">{requirement.assignedEffort || '默认'}</Tag>
            {requirement.assignedServiceTier ? <Tag color="gold">{requirement.assignedServiceTier}</Tag> : null}
            <span className={styles.assignmentExecution}>{executionLabel(requirement.assignedExecution)}</span>
          </div>
        ) : null}
        {(isActive || isPaused || requirement.status === 'completed' || requirement.status === 'review' || requirement.status === 'done') ? (
          <div className={styles.cardProgress}><Progress percent={progressOf(requirement)} size="small" status={requirement.status === 'blocked' ? 'exception' : undefined} /><span>{requirement.reviewVerdict ? requirement.nextAction : requirement.progressNote || '等待执行'}</span></div>
        ) : null}
        <div className={styles.cardActions} onClick={(event) => event.stopPropagation()}>
          {canEditRequirementPlan(requirement) && !requirement.workflow ? <Tooltip title="AI 优化需求（手动触发）"><Button size="small" className={styles.cardOptimize} icon={<RobotOutlined />} loading={isBusy} disabled={!requirement.workspacePath} onClick={() => void mutate(requirement, 'refine')}>优化</Button></Tooltip> : null}
          {needsHistoricalReview(requirement) ? <Button size="small" icon={<PlusOutlined />} onClick={() => openHistoricalReview(requirement)}>创建复核需求</Button> : null}
          {requirement.status === 'idea' && !requirement.sessionId && !requirement.activeStageRunId ? <Tooltip title="确认进入排期"><Button size="small" icon={<CheckCircleOutlined />} loading={isBusy} disabled={!requirement.workspacePath} onClick={() => void mutate(requirement, 'confirm')} /></Tooltip> : null}
          {renderDispatch(requirement, true)}
          {requirement.status === 'completed' && !requirement.workflow ? <Tooltip title="开始 Review"><Button size="small" icon={<CheckCircleOutlined />} loading={isBusy} onClick={() => void mutate(requirement, 'review')} /></Tooltip> : null}
          {renderReview(requirement)}
          {canPublishSource(requirement) ? <Button size="small" icon={<BranchesOutlined />} disabled={isBusy} onClick={() => openSourcePublication(requirement)}>{hasPublishedSource(requirement) ? '查看源码分支' : '提交到源码分支'}</Button> : null}
          {requirement.status === 'blocked' && !requirement.sessionId && !requirement.activeStageRunId ? <Tooltip title="重新排期"><Button size="small" icon={<ReloadOutlined />} loading={isBusy} onClick={() => void mutate(requirement, 'confirm')} /></Tooltip> : null}
          {requirement.workflow && requirement.activeStageRunId ? <Button size="small" onClick={() => openDetail(requirement)}>查看阶段与控制</Button> : null}
          {isActive && !requirement.workflow ? <>
            <Tooltip title="暂停执行"><Button size="small" icon={<PauseCircleOutlined />} loading={isBusy} onClick={() => void mutate(requirement, 'pause')}>暂停</Button></Tooltip>
            <Tooltip title="取消执行"><Button size="small" danger icon={<StopOutlined />} loading={isBusy} onClick={() => void mutate(requirement, 'cancel')}>取消</Button></Tooltip>
          </> : null}
          {isPaused && !requirement.workflow ? <><Tooltip title="继续执行"><Button size="small" type="primary" icon={<PlayCircleOutlined />} loading={isBusy} onClick={() => void mutate(requirement, 'resume')}>继续</Button></Tooltip><Button size="small" danger icon={<StopOutlined />} loading={isBusy} onClick={() => void mutate(requirement, 'cancel')}>取消</Button></> : null}
          {renderManagementActions(requirement)}
          <span className={styles.cardTime}>{new Date(requirement.updatedAt).toLocaleString('zh-CN', { hour12: false })}</span>
        </div>
      </article>
    );
  }

  return (
    <main className={`${styles.page} aih-panel-enter`}>
      <header className={`${styles.hero} hud-panel hud-panel--sm`}>
        <div className={styles.heroMain}>
          <span className={styles.eyebrow}>SYS // REQUIREMENT OPS</span>
          <h1>需求管理</h1>
          <p>想法池、排期与 AI 执行进度在同一条流水线上。工作区直接复用 AI 会话 → Work 里的项目和远程工作区。</p>
          <div className={styles.metrics}>
            <span><strong>{counts.idea}</strong><em>想法</em></span><span><strong>{counts.ready}</strong><em>待排期</em></span>
            <span><strong>{counts.running}</strong><em>执行中</em></span><span><strong>{counts.paused}</strong><em>已暂停</em></span>
            {counts.held ? <span><strong>{counts.held}</strong><em>结果待核对</em></span> : null}
            <span><strong>{counts.completed}</strong><em>已完成</em></span><span><strong>{counts.review}</strong><em>Review</em></span><span><strong>{counts.done}</strong><em>已验收快照</em></span>
          </div>
        </div>
        <div className={styles.heroActions}>
          <div className={styles.schedulerCard}>
            <div className={styles.schedulerHead}><span className={styles.schedulerTitle}><RobotOutlined /> 调度器</span><Switch size="small" checked={Boolean(snapshot?.settings?.enabled)} onChange={(checked) => void toggleScheduler(checked)} /></div>
            <div className={styles.schedulerMeta}><Tag color="purple">{scheduler?.serverLabel || '本地'}</Tag><Tag color="geekblue">{scheduler?.provider || '未配置'} / {scheduler?.model || '未配置'} / {scheduler?.reasoningEffort || '—'}</Tag>{scheduler?.serviceTier ? <Tag color="gold">{scheduler.serviceTier}</Tag> : null}<span className={styles.liveDot} data-live={live ? 'on' : 'off'}>{live ? '实时同步' : '连接断开'}</span></div>
            <div className={styles.schedulerStats}><span>运行 {scheduler?.running ?? 0}</span>{scheduler?.unconfirmed ? <span>保留名额 {scheduler.unconfirmed}</span> : null}<span>并行 {scheduler?.maxParallel ?? 2}</span><span>上次 {scheduler?.lastRun ? new Date(scheduler.lastRun).toLocaleTimeString('zh-CN', { hour12: false }) : '—'}</span></div>
            <Space size={4} wrap><Button size="small" icon={<ThunderboltOutlined />} onClick={() => void runScheduler()}>运行调度</Button><Button size="small" icon={<SettingOutlined />} onClick={openSchedulerSettings}>配置</Button></Space>
          </div>
          <div className={styles.primaryActions}>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>新建需求</Button>
            <Button icon={<ImportOutlined />} onClick={() => setImportOpen(true)}>导入</Button>
            <Button icon={<FolderOpenOutlined />} href="/ui/work">打开 Work</Button>
          </div>
        </div>
      </header>

      {error ? <div className={styles.inlineError} role="status"><ExclamationCircleOutlined /> {error}<Button size="small" type="link" onClick={() => void refresh()}>重试</Button></div> : null}
      {scheduler?.lastError ? <div className={styles.inlineNote} role="status"><ClockCircleOutlined /> 调度器：{scheduler.lastError}</div> : null}
      {!workspacesLoading && workWorkspaces.length === 0 ? <div className={styles.inlineNote} role="status"><FolderOpenOutlined /> 还没有 Work 工作区。请先在 AI 会话 → Work 打开一个本地项目或远程工作区，需求才能绑定和执行。</div> : null}

      <section className={styles.workspaceSummary} aria-label="当前工作区概览">
        <div className={styles.workspaceSummaryIdentity}>
          <span><FolderOpenOutlined /> {workspaceFilter === 'all' ? '全部工作区' : workspaceOption(workspaceFilter)?.label || pathLabel(workspaceFilter)}</span>
          <code>{workspaceFilter === 'all' ? '选择 workspace，聚焦一个项目的需求、执行和验收' : workspaceFilter}</code>
        </div>
        <div className={styles.workspaceSummaryStats}>
          <span><strong>{workspaceSummary.total}</strong>需求</span>
          <span><strong>{workspaceSummary.active}</strong>执行 / 暂停</span>
          {workspaceSummary.held ? <span><strong>{workspaceSummary.held}</strong>结果待核对</span> : null}
          <span><strong>{workspaceSummary.review}</strong>待验收</span>
          <span><strong>{workspaceSummary.blocked}</strong>受阻</span>
          <span><strong>{workspaceSummary.done}</strong>已验收快照</span>
          <span><strong>{workspaceSummary.source}</strong>已建源码分支</span>
          {workspaceSummary.historical ? <span><strong>{workspaceSummary.historical}</strong>历史待复核</span> : null}
        </div>
      </section>

      <section className={styles.toolbar}>
        <Input.Search allowClear value={query} onChange={(event) => setQuery(event.target.value)} placeholder="搜索需求、描述或工作区" className={styles.search} />
        <Select value={workspaceFilter} onChange={setWorkspaceFilter} options={workspaceOptions} className={styles.workspaceFilter} showSearch optionFilterProp="label" aria-label="筛选工作区" />
        <Segmented value={view} onChange={(value) => setView(value as ViewMode)} options={[
          { label: '看板', value: 'kanban', icon: <AppstoreOutlined /> },
          { label: '待办', value: 'todos', icon: <CheckCircleOutlined /> },
          { label: '列表', value: 'list', icon: <UnorderedListOutlined /> }
        ]} />
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => { void refresh(); void loadWorkWorkspaces(activeServerProfileId); }}>刷新</Button>
      </section>

      <section className={styles.stageRail} aria-label="需求阶段">
        <button type="button" className={styles.stageOverview} data-active={stageFilter === 'overview'} onClick={() => setStageFilter('overview')}>
          <span className={styles.stageOverviewLabel}>当前活动</span>
          <strong>{filtered.length - stageCounts.archived}</strong>
          <small>{stageCounts.archived ? `历史归档 ${stageCounts.archived} 条 · 点击阶段查看` : '点击阶段查看完整流转'}</small>
        </button>
        <div className={styles.stageRailScroll}>
          {STAGE_ORDER.map((status) => (
            <button
              type="button"
              key={status}
              className={styles.stageChip}
              data-active={stageFilter === status || (stageFilter === 'overview' && activeStage === status)}
              data-empty={stageCounts[status] === 0}
              onClick={() => setStageFilter(status)}
              title={`${STAGE_GROUP[status]} · ${STAGE_LABEL[status]}`}
            >
              <span className={styles.stageChipGroup}>{STAGE_GROUP[status]}</span>
              <span className={styles.stageChipLabel}>{STAGE_LABEL[status]}</span>
              <strong>{stageCounts[status]}</strong>
            </button>
          ))}
        </div>
      </section>

      {view === 'kanban' ? (
        stageFilter === 'overview' ? (
          <section className={styles.stageOverviewBoard} aria-label="全部需求阶段">
            <div className={styles.stageOverviewHead}>
              <div><span className={styles.stageBoardEyebrow}>全阶段视图</span><h2>需求流程总览</h2><p>每个阶段都可见；需求过多时在阶段内部滚动或折叠。</p></div>
              <Tag color="blue">{filtered.length - stageCounts.archived} 条活动 · 归档 {stageCounts.archived}</Tag>
            </div>
            <div className={styles.stageLaneGrid}>
              {STAGE_ORDER.map((status) => {
                const items = filtered.filter((item) => item.status === status);
                const collapsed = Boolean(collapsedStages[status]);
                return (
                  <section key={status} className={styles.stageLane} data-empty={items.length === 0} data-collapsed={collapsed}>
                    <button type="button" className={styles.stageLaneHead} onClick={() => setCollapsedStages((current) => ({ ...current, [status]: !current[status] }))} aria-expanded={!collapsed}>
                      <span><small>{STAGE_GROUP[status]}</small><strong>{STAGE_LABEL[status]}</strong></span><span className={styles.stageLaneCount}>{items.length}</span>
                    </button>
                    {!collapsed ? <div className={styles.stageLaneBody}>{items.length ? items.slice(0, 12).map((item) => renderCard(item)) : <span className={styles.stageLaneEmpty}>暂无需求</span>}{items.length > 12 ? <button type="button" className={styles.stageLaneMore} onClick={() => setStageFilter(status)}>还有 {items.length - 12} 条，查看全部</button> : null}</div> : null}
                  </section>
                );
              })}
            </div>
          </section>
        ) : (
        <section className={styles.stageBoard}>
          <div className={styles.stageBoardHead}>
            <div>
              <span className={styles.stageBoardEyebrow}>{STAGE_GROUP[activeStage]}</span>
              <h2>{STAGE_LABEL[activeStage]}</h2>
              <p>{stageItems.length ? `${stageItems.length} 条需求处于此阶段` : '当前阶段没有需求，可点击上方阶段查看其它卡片'}</p>
            </div>
            <Tag color={STATUS_TONE[activeStage]}>{STAGE_LABEL[activeStage]} · {stageCounts[activeStage]}</Tag>
          </div>
          <div className={styles.stageCardGrid}>
            {stageItems.length ? stagePageItems.map((item) => renderCard(item)) : <div className={styles.stageEmpty}>当前阶段暂无需求</div>}
          </div>
          {stageItems.length > stagePageSize ? (
            <div className={styles.stagePagination}>
              <span>显示 {(stagePage - 1) * stagePageSize + 1}–{Math.min(stagePage * stagePageSize, stageItems.length)} / {stageItems.length}</span>
              <Pagination
                size="small"
                current={stagePage}
                pageSize={stagePageSize}
                total={stageItems.length}
                showSizeChanger={false}
                onChange={setStagePage}
              />
            </div>
          ) : null}
        </section>
        )
      ) : view === 'todos' ? (
        <Card className={styles.tableCard} bordered={false}>
          <Table<TodoRow> rowKey="key" size="small" columns={todoColumns} dataSource={todoRows} pagination={{ pageSize: 20, showSizeChanger: false, hideOnSinglePage: true }} scroll={{ x: 760 }} locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有待办" /> }} />
        </Card>
      ) : (
        <Card className={styles.tableCard} bordered={false}>
          <Table<Requirement> rowKey="id" size="small" columns={columns} dataSource={visibleRequirements} pagination={{ pageSize: 20, showSizeChanger: false, hideOnSinglePage: true }} scroll={{ x: 980 }} locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有需求" /> }} />
        </Card>
      )}

      <Drawer rootClassName={styles.detailDrawer} open={Boolean(detail)} onClose={closeDetail} width={620}
        title={detail ? <span className={styles.drawerTitle}><span className={styles.drawerTitleText} title={detail.title}>{detail.title}</span>{needsHistoricalReview(detail) ? <Tag color="orange">待复核</Tag> : statusTag(detail)}</span> : '需求详情'}
        extra={detail ? (
          <Space size={4} wrap>
            {canEditRequirementPlan(detail) && !detail.workflow ? <Button size="small" icon={<RobotOutlined />} loading={busyId === detail.id} onClick={() => void mutate(detail, 'refine')}>AI 优化</Button> : null}
            {canEditRequirementPlan(detail) ? <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(detail)}>编辑</Button> : null}
            {needsHistoricalReview(detail) ? <Button size="small" icon={<PlusOutlined />} onClick={() => openHistoricalReview(detail)}>创建复核需求</Button> : null}
            {detail.status === 'idea' && !detail.sessionId && !detail.activeStageRunId ? <Button size="small" type="primary" icon={<CheckCircleOutlined />} onClick={() => void mutate(detail, 'confirm')}>确认排期</Button> : null}
            {renderDispatch(detail)}
            {detail.status === 'completed' && !detail.workflow ? <Button size="small" type="primary" icon={<CheckCircleOutlined />} onClick={() => void mutate(detail, 'review')}>开始 Review</Button> : null}
            {renderReview(detail)}
            {canPublishSource(detail) ? <Button size="small" icon={<BranchesOutlined />} disabled={busyId === detail.id} onClick={() => openSourcePublication(detail)}>{hasPublishedSource(detail) ? '查看源码分支' : '提交到源码分支'}</Button> : null}
            {detail.status === 'blocked' && !detail.sessionId && !detail.activeStageRunId ? <Button size="small" icon={<ReloadOutlined />} onClick={() => void mutate(detail, 'confirm')}>重新排期</Button> : null}
            {['queued', 'running', 'waiting'].includes(detail.status) && !detail.workflow ? <>
              <Button size="small" icon={<PauseCircleOutlined />} onClick={() => void mutate(detail, 'pause')}>暂停</Button>
              <Button size="small" danger icon={<StopOutlined />} onClick={() => void mutate(detail, 'cancel')}>取消</Button>
            </> : null}
            {detail.status === 'paused' && !detail.workflow ? <><Button size="small" type="primary" icon={<PlayCircleOutlined />} onClick={() => void mutate(detail, 'resume')}>继续</Button><Button size="small" danger icon={<StopOutlined />} onClick={() => void mutate(detail, 'cancel')}>取消</Button></> : null}
            {renderManagementActions(detail)}
          </Space>
        ) : null}>
        {detail ? (
          <div className={styles.detail}>
            <div className={styles.detailTags}>
              {needsHistoricalReview(detail) ? <Tag color="orange">历史记录 · 待复核</Tag> : statusTag(detail)}{modeTag(detail.mode)}<Tag icon={<FolderOpenOutlined />}>{workspaceName(detail)}</Tag>
              <Tag color={detail.parallel ? 'green' : 'default'}>{detail.parallel ? '可并行' : '顺序执行'}</Tag>
              {detail.refinedAt ? <Tag color="purple">AI 已优化 · {(detail.steps || []).length} 步</Tag> : null}
              {todoHref ? <Button size="small" type="link" icon={<LinkOutlined />} href={todoHref}>返回 Markdown 待办</Button>
                : detail.source !== 'manual' ? <Tag color="gold">{detail.source}</Tag> : null}
            </div>
            {detail.workspacePath ? <code className={styles.pathCode}>{detail.workspaceKind === 'connector' ? `本地工作区 · ${workspaceDetail(detail)}（执行时镜像，完成后写回）` : detail.workspacePath}</code> : <div className={styles.inlineNote}><FolderOpenOutlined /> 还没有绑定 Work 工作区。请编辑并选择 AI 会话 → Work 里的项目或远程工作区。</div>}
            <div className={styles.detailProgress}><Progress percent={progressOf(detail)} status={detail.status === 'blocked' ? 'exception' : undefined} /><span>{needsHistoricalReview(detail) ? '历史完成标记；尚无本轮复核结果' : detail.currentAction || detail.progressNote || '等待调度'}</span></div>
            {detail.status === 'ready' && detail.nextAction && (detail.activeStageRunId || detail.workspaceBlockedBy) ? <div className={styles.inlineNote}>下一步：{detail.nextAction}</div> : null}
            {detail.stageAccountIssue ? <div className={styles.inlineNote} role="status"><ExclamationCircleOutlined /> {detail.stageAccountIssue}。请核对账号状态后刷新，未领取下一阶段。</div> : null}
            {detail.lastError ? <div className={styles.inlineError}><ExclamationCircleOutlined /> {detail.lastError}</div> : null}
            {detail.commitError ? <div className={styles.inlineError}><ExclamationCircleOutlined /> 快照保存失败：{detail.commitError}</div> : null}
            {detail.status === 'review' ? <div className={styles.inlineNote}><CheckCircleOutlined /> {detail.workflow ? '独立 AI Review 绑定固定候选 SHA。请核对阶段结果与真实差异；需要修改时使用阶段纠偏，最终人工验收必须批准同一候选。' : '请在 Work 中检查实际改动与验证结果。执行步骤由会话证据更新；如有偏差，请从对应步骤退回返工。'}{hasExecutionEvidence(detail) ? '确认 Review 通过后保存验收快照。' : '当前执行证据不完整，暂不能验收。'}</div> : null}
            {needsHistoricalReview(detail) ? <div className={styles.inlineNote}>此历史记录缺少完整的 Review 验收快照凭证，不能满足前置依赖。可以创建后续复核需求，重新检查实际改动与验证结果；原始记录会保留。</div> : null}
            {detail.reviewSummary ? <section className={styles.detailSection}>
              <h3>Review 结论</h3>
              <div className={styles.detailTags}><Tag>第 {detail.reviewedRevision || 1} 轮</Tag><span className={styles.muted}>{formatTime(detail.reviewedAt || 0)}</span></div>
              <pre className={styles.description}>{detail.reviewSummary}</pre>
            </section> : null}
            {detail.commitSha ? (
              <section className={styles.detailSection}>
                <h3>{needsHistoricalReview(detail) ? '历史凭证记录' : '验收快照'}</h3>
                {hasReviewedSubmission(detail) && detail.reviewSnapshot ? <Button size="small" onClick={() => setReviewing(detail)}>查看验收记录</Button> : null}
                {!needsHistoricalReview(detail) ? <p className={styles.muted}>快照固定本轮验收结果；验收后可提交到独立源码分支，远程推送与部署由后续发布步骤完成。</p> : null}
                <div className={styles.assignmentGrid}>
                  <div><span>验收快照 SHA</span><strong className={styles.monoValue}>{detail.commitSha}</strong></div>
                  {detail.reviewedCommitSha ? <div><span>Review 固定 SHA</span><strong className={styles.monoValue}>{detail.reviewedCommitSha}</strong></div> : null}
                  <div><span>保存方式</span><strong>工作区验收快照</strong></div>
                  <div><span>保存时间</span><strong>{formatTime(detail.submittedAt)}</strong></div>
                  <div><span>快照说明</span><strong>{detail.commitMessage || detail.title}</strong></div>
                </div>
              </section>
            ) : null}
            <SourcePublicationReceipt requirement={detail} />
            <RequirementStageRuns key={detail.id} device={target} requirement={detail} onChanged={() => refresh({ silent: true })} />
            <details className={styles.detailSection}>
              <summary>{detail.workflow ? 'Do 调度请求记录' : '调度请求记录'}{detail.assignedAt ? <span className={styles.muted}> · {detail.assignedProvider} · {detail.assignedAccountRef || '自动选号'}</span> : null}</summary>
              {detail.assignedAt ? (
                <div className={styles.assignmentGrid}>
                  <div><span>执行 Server</span><strong>{detail.assignedServerLabel || '本地（当前 Server）'}</strong></div>
                  <div><span>Provider</span><strong>{detail.assignedProvider || '—'}</strong></div>
                  <div><span>Harness</span><strong>{detail.assignedHarness || detail.assignedProvider || '—'}</strong></div>
                  <div><span>执行方式</span><strong>{executionLabel(detail.assignedExecution)}</strong></div>
                  <div><span>账号</span><strong>{detail.assignedAccountRef || '自动选号'}</strong></div>
                  <div><span>模型</span><strong>{detail.assignedModel || '—'}</strong></div>
                  <div><span>思考强度</span><strong>{detail.assignedEffort || '默认（由模型决定）'}</strong></div>
                  <div><span>服务模式</span><strong>{detail.assignedServiceTier === 'fast' ? 'fast · 快速模式' : detail.assignedServiceTier || '标准模式'}</strong></div>
                  <div><span>分配时间</span><strong>{formatTime(detail.assignedAt)}</strong></div>
                  <div><span>会话</span><strong>{detail.sessionId || '—'}</strong></div>
                </div>
              ) : <div className={styles.muted}>尚未调度实施会话。这里记录分配给执行器的 provider/harness、账号、模型与思考强度；原生实际观测请查看阶段证据。</div>}
            </details>
            <details className={styles.detailSection} open={!detail.sessionId}><summary>需求说明与验收标准</summary><pre className={styles.description}>{detail.description || '暂无描述'}</pre></details>
            <RequirementDependencies requirement={detail} requirements={requirements} onOpen={openDetail} />
            <RequirementExecutionDetail
              device={target}
              requirement={detail}
              onChanged={onExecutionChanged}
              onToggleStep={(index) => void toggleStep(detail, index)}
            />


          </div>
        ) : null}
      </Drawer>

      {reviewing ? <RequirementReviewSubmit key={reviewing.id} device={target} supported={snapshot?.supportsAtomicReview === true}
        requirement={reviewing}
        currentRequirement={requirements.find((item) => item.id === reviewing.id)}
        onCancel={() => setReviewing(null)}
        onSubmitted={async (updated) => { setReviewing(null); await onExecutionChanged(updated); }}
      /> : null}

      {sourcePublishing ? <RequirementSourcePublication key={sourcePublishing.id} device={target} supported={snapshot?.supportsAtomicReview === true}
        requirement={sourcePublishing} currentRequirement={requirements.find((item) => item.id === sourcePublishing.id)}
        onCancel={() => setSourcePublishing(null)}
        onPublished={async (updated) => { setSourcePublishing(null); await onExecutionChanged(updated); }} /> : null}

      <Modal open={editorOpen} title={editing ? '编辑需求' : '新建需求'} confirmLoading={savingEditor}
        onCancel={() => { if (!saving.current) setEditorOpen(false); }} onOk={() => void submitEditor()} okText={editing ? '保存' : '创建'}
        okButtonProps={{ disabled: Boolean(staleEdit || validateStageWorkflow(editorWorkflow, stageCatalog, stageUnsupportedReason)) }} width={editorWorkflow ? 860 : 640} destroyOnClose>
        {staleEdit && !savingEditor ? <p role="status">需求已更新、删除或进入执行，未保存。草稿仍在此处，请先复制改动，再重新打开核对。</p> : null}
        <Form form={form} layout="vertical" className={styles.form}>
          <Form.Item name="title" label="标题" rules={[{ required: true, message: '请输入需求标题' }]}><Input placeholder="例如：把需求管理接入项目办公室" /></Form.Item>
          <Form.Item name="description" label="描述"><Input.TextArea rows={5} placeholder={editorWorkflow ? '说明目标、范围、约束与验收标准，并在下方填写验收步骤；Plan 将据此制定实施方案。' : '说明目标、范围、约束与验收标准；执行前可用 AI 协助拆解步骤。'} /></Form.Item>
          <div className={styles.formRow}>
            <Form.Item name="status" label="状态" initialValue="idea"><Select options={[{ label: '想法（未确认）', value: 'idea' }, { label: '待排期（已确认）', value: 'ready' }]} disabled={Boolean(editing)} /></Form.Item>
            <Form.Item name="priority" label="优先级" initialValue={1}><Select options={[{ label: '高', value: 0 }, { label: '普通', value: 1 }, { label: '低', value: 2 }]} /></Form.Item>
          </div>
          <Form.Item name="workspacePath" label="Work 工作区" extra="与 AI 会话 → Work 的工作区同一概念；远程工作区会自动使用影子路径，本地 Connector 工作区会在执行时镜像并在完成后写回。">
            <Select allowClear showSearch options={requirementWorkspaceOptions} onChange={() => form.setFieldsValue({ dependsOn: [] })} placeholder={requirementWorkspaceOptions.length ? '选择 Work 中的项目或远程工作区' : '还没有 Work 工作区，请先去 AI 会话 → Work 打开项目'} />
          </Form.Item>
          <div className={styles.formRow}>
            <Form.Item name="mode" label={editorWorkflow ? 'Do 执行模式' : '执行模式'} initialValue="plan"><Select options={[{ label: editorWorkflow ? 'plan · 单轮实施' : 'plan · 先计划', value: 'plan' }, { label: 'goal · 目标驱动', value: 'goal' }, { label: 'loop · 自动验收循环', value: 'loop' }]} /></Form.Item>
            <Form.Item name="parallel" label="允许并行" valuePropName="checked" initialValue={false}><Switch checkedChildren="并行" unCheckedChildren="顺序" /></Form.Item>
          </div>
          <Form.Item name="workflow" validateTrigger={[]} rules={[{ validator: async (_rule, value) => {
            const reason = validateStageWorkflow(value, stageCatalog, stageUnsupportedReason);
            if (reason) throw new Error(reason);
          } }]}>
            <RequirementStageConfig original={editing?.workflow} settings={snapshot?.settings} unsupportedReason={stageUnsupportedReason} onCatalog={setStageCatalog} />
          </Form.Item>
          <Form.Item name="dependsOn" label="前置需求" extra="只列出当前工作区的需求；前置需求必须经过 Review 并保存验收快照，后续任务才会执行。">
            <Select mode="multiple" allowClear showSearch optionFilterProp="label" options={dependencyOptions} disabled={!editorWorkspacePath} placeholder={editorWorkspacePath ? '选择必须先完成的需求' : '先选择工作区'} />
          </Form.Item>
          {snapshot?.supportsPublishedDependencies ? <Form.Item name="requirePublishedDependencies" label="要求前置源码分支" valuePropName="checked"
            dependencies={['dependsOn']} rules={[{ validator: async (_, enabled) => {
              if (enabled && !form.getFieldValue('dependsOn')?.length) throw new Error('请先选择前置需求，或关闭源码分支要求');
            } }]} extra="用于构建和发行。所有直接前置需求还须提交源码分支，启动前将核对 Git 回执。">
            <Switch disabled={!editorDependencies?.length && !form.getFieldValue('requirePublishedDependencies')} />
          </Form.Item> : null}
          <Form.Item label={editorWorkflow ? '验收步骤（排期前至少一条）' : '步骤（可留空，由 AI 拆解）'} extra={editorWorkflow ? '想法阶段可暂留空。进入排期或执行前须填写明确验收步骤；Plan 为既定验收要求制定实施方案，步骤完成状态由实际执行证据更新。' : undefined}>
            <Form.List name="steps" rules={[{ validator: async (_rule, values) => {
              if (form.getFieldValue('workflow') && form.getFieldValue('status') === 'ready'
                && !(values || []).some((step: { text?: string }) => Boolean(step.text?.trim()))) {
                throw new Error('阶段流程进入排期前，至少填写一条明确的验收步骤。');
              }
            } }]}>{(fields, { add, remove }, { errors }) => (
              <div className={styles.stepEditor}>
                {fields.map((field, index) => (
                  <div key={field.key} className={styles.stepEditorRow}>
                    <span className={styles.stepIndex}>{index + 1}</span>
                    <Form.Item name={[field.name, 'text']} noStyle><Input placeholder="步骤内容" /></Form.Item>
                    <Button size="small" type="text" danger icon={<DeleteOutlined />} onClick={() => remove(field.name)} />
                  </div>
                ))}
                <Button size="small" icon={<PlusOutlined />} onClick={() => add({ text: '' })}>添加步骤</Button>
                <Form.ErrorList errors={errors} />
              </div>
            )}</Form.List>
          </Form.Item>
        </Form>
      </Modal>

      <Modal open={importOpen} title="导入 TodoList" onCancel={() => setImportOpen(false)} onOk={() => void submitImport()} okText="导入" width={680} destroyOnClose>
        <Form form={importForm} layout="vertical" initialValues={{ format: 'auto' }}>
          <div className={styles.formRow}>
            <Form.Item name="format" label="格式"><Select options={[{ label: '自动识别', value: 'auto' }, { label: 'Markdown 清单', value: 'markdown' }, { label: 'Todoist JSON', value: 'todoist' }, { label: 'Trello JSON', value: 'trello' }, { label: 'CSV', value: 'csv' }, { label: '通用 JSON', value: 'json' }]} /></Form.Item>
            <Form.Item name="workspacePath" label="导入后绑定 Work 工作区"><Select allowClear showSearch options={requirementWorkspaceOptions} placeholder="留空则先进入想法池" /></Form.Item>
          </div>
          <Form.Item name="content" label="内容" rules={[{ required: true, message: '粘贴要导入的内容' }]}><Input.TextArea rows={10} placeholder="支持 - [ ] 任务、Todoist/Trello 导出 JSON、CSV 或通用 JSON。" /></Form.Item>
        </Form>
      </Modal>

      <Modal open={schedulerOpen} title="调度器配置" onCancel={() => setSchedulerOpen(false)} onOk={() => void saveSchedulerSettings()} okText="保存" width={560} destroyOnClose>
        <Form form={schedulerForm} layout="vertical">
          {schedulerProvider && !schedulerOptionsLoading && !schedulerProviderAvailable ? (
            <div className={styles.inlineError} role="status">
              <ExclamationCircleOutlined /> 当前 Provider「{schedulerProvider}」在此服务器没有可用账号；请重新选择，或先在账号管理里添加账号。
            </div>
          ) : null}
          {!schedulerProvider && !schedulerOptionsLoading ? (
            <div className={styles.inlineNote} role="status"><ExclamationCircleOutlined /> 尚未选择 Provider/Model；保存前请从可用账号中选择。</div>
          ) : null}
          <Form.Item name="enabled" label="自动调度" valuePropName="checked"><Switch checkedChildren="启用" unCheckedChildren="暂停" /></Form.Item>
          <Form.Item name="serverProfileId" label="执行 Server" extra="留空在当前 Server 执行；选择远端 Server 时，工作区、账号与模型目录都按目标 Server 加载。">
            <Select options={schedulerServerOptions} onChange={handleSchedulerServerChange} placeholder="本地（当前 Server）" />
          </Form.Item>
          <Form.Item name="serverLabel" hidden><Input /></Form.Item>
          {schedulerOptionsError ? <div className={styles.inlineError} role="status"><ExclamationCircleOutlined /> {schedulerOptionsError}</div> : null}
          <div className={styles.formRow}>
            <Form.Item name="provider" label="Provider">
              <Select loading={schedulerOptionsLoading} options={schedulerProviderOptions} onChange={handleSchedulerProviderChange} showSearch placeholder="选择有可用账号的 Provider" />
            </Form.Item>
            <Form.Item name="model" label="Model">
              <Select loading={schedulerOptionsLoading} options={schedulerModelOptions} onChange={handleSchedulerModelChange} showSearch placeholder="选择该 Provider 的模型" />
            </Form.Item>
          </div>
          <div className={styles.formRow}>
            <Form.Item
              name="accountRef"
              label="执行账号"
              extra="留空自动选号；Codex 留空默认走网关池化，也可显式选择网关或账号"
            >
              <Select
                loading={schedulerOptionsLoading}
                options={schedulerAccountOptions}
                showSearch
                allowClear
                placeholder="自动选号（推荐）"
              />
            </Form.Item>
            <Form.Item
              name="reasoningEffort"
              label="思考强度"
              extra={derivedSchedulerEffort
                ? '该模型的思考强度由模型 ID 决定'
                : schedulerIndependentEffort
                  ? 'Codex 原生会话会消费这个 effort'
                  : schedulerProvider === 'agy'
                    ? 'AGY 不提供独立 effort，模型变体即强度'
                    : '该 Provider 暂不暴露独立 effort，使用默认值'}
            >
              <Select disabled={schedulerEffortDisabled} options={schedulerEffortOptions} />
            </Form.Item>
          </div>
          <Form.Item name="serviceTier" label="服务模式" extra="Codex 执行时传入此模式；保存后用于后续新调度，不改变正在运行的会话。">
            <Select disabled={schedulerProvider !== 'codex'} options={[{ label: '标准模式', value: '' }, { label: 'fast · 快速模式', value: 'fast' }]} />
          </Form.Item>
          <Form.Item name="maxParallel" label="全局最大并行数"><InputNumber min={1} max={8} style={{ width: '100%' }} /></Form.Item>
          <div className={styles.muted}>Provider / 模型 / 执行账号均来自当前服务器的可用账号与模型目录；执行账号留空即自动选号。AGY 的思考强度编码在模型变体（如 -low / -high / -xhigh）中，选中模型即选中强度。</div>
        </Form>
      </Modal>
    </main>
  );
}

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Input,
  Modal,
  Popconfirm,
  Segmented,
  Select,
  Space,
  Switch,
  Tag,
  TimePicker,
  Tooltip,
  message
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import type { ProColumns } from '@ant-design/pro-components';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  LoadingOutlined,
  MinusCircleOutlined,
  PauseCircleOutlined,
  PlusOutlined,
  ReloadOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import AnimatedValue from '@/components/ui/AnimatedValue';
import HudSkeleton from '@/components/ui/HudSkeleton';
import InlineNote from '@/components/ui/InlineNote';
import PageScaffold from '@/components/ui/PageScaffold';
import Reveal from '@/components/ui/Reveal';
import SaveActionBar from '@/components/ui/SaveActionBar';
import SectionCard from '@/components/ui/SectionCard';
import ListTable from '@/components/ui/ListTable';
import { SettingRow, SettingSection } from '@/components/ui/SettingSection';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import HudStateView from '@/components/hud/HudStateView';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';
import { scheduledTasksAPI } from '@/services/scheduled-tasks';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { useDeviceOperationScope, useActiveDeviceScope } from '@/hooks/use-device-operation-scope';
import { useSettingsScope } from '@/features/settings/use-upstream-429-settings-scope';
import { ActivityParamFields } from '@/features/accounts/ActivityParamFields';
import { getAccountPrimaryLabel, getAccountSecondaryLabel } from '@/features/accounts/AccountBadges';
import type {
  ActivityParamField,
  ActivityParamOption,
  ActivityProbeResult,
  ScheduledTask,
  ScheduledTaskEvent,
  ScheduledTaskRecord,
  ScheduledTaskSchedule
} from '@/types';
import dayjs from 'dayjs';
import './ScheduledTasks.css';

const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];

type TaskFilter = 'all' | 'enabled' | 'paused' | 'running' | 'failed' | 'partial';

type EditorState = {
  open: boolean;
  editing: ScheduledTask | null;
  eventId: string;
  name: string;
  command: string;
  cwd: string;
  /** 活动事件的抽象参数（key → 值），语义由服务端描述符声明。 */
  activityParams: Record<string, unknown>;
  scheduleKind: ScheduledTaskSchedule['kind'];
  at: string;
  weekday: number;
  hours: number;
  minutes: number;
  /** cron 表达式（原生 5 段） */
  expression: string;
  enabled: boolean;
};

const EMPTY_EDITOR: EditorState = {
  open: false,
  editing: null,
  eventId: '',
  name: '',
  command: '',
  cwd: '',
  activityParams: {},
  scheduleKind: 'daily',
  at: '20:00',
  weekday: 1,
  hours: 6,
  minutes: 0,
  expression: '0 20 * * *',
  enabled: true
};

function pad2(value: number) {
  return String(value).padStart(2, '0');
}

function formatTime(timestamp?: number) {
  if (!timestamp) return '—';
  const d = new Date(timestamp);
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function formatFullTime(timestamp?: number) {
  if (!timestamp) return '尚未运行';
  const d = new Date(timestamp);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

function isFailedStatus(status?: string) {
  const value = String(status || '').toLowerCase();
  return value === 'error' || value === 'failed';
}

function isPartialStatus(status?: string) {
  return String(status || '').toLowerCase() === 'partial';
}

function recordSummaryText(row: ScheduledTaskRecord) {
  const summary = String(row.summary || '').trim();
  const errorSummary = String(row.errorSummary || '').trim();
  const error = String(row.error || '').trim();
  // 部分成功时 failure-only 的 errorSummary 会掩盖成功账号数，优先展示完整摘要。
  if (isPartialStatus(row.status)) return summary || errorSummary || error || '—';
  return errorSummary || error || summary || '—';
}

function recordStatusTag(status: string) {
  const value = String(status || '').toLowerCase();
  if (value === 'ok' || value === 'succeeded') {
    return <Tag color="green" icon={<CheckCircleOutlined />}>成功</Tag>;
  }
  if (value === 'partial') {
    return <Tag color="orange" icon={<ExclamationCircleOutlined />}>部分成功</Tag>;
  }
  if (value === 'skipped') {
    return <Tag icon={<MinusCircleOutlined />}>跳过</Tag>;
  }
  if (value === 'error' || value === 'failed') {
    return <Tag color="red" icon={<CloseCircleOutlined />}>失败</Tag>;
  }
  if (value === 'running' || value === 'queued') {
    return <Tag color="blue" icon={<LoadingOutlined spin />}>运行中</Tag>;
  }
  return <Tag icon={<MinusCircleOutlined />}>未运行</Tag>;
}

function taskStateTag(task: ScheduledTask) {
  if (task.running) {
    return <Tag color="blue" icon={<LoadingOutlined spin />}>运行中</Tag>;
  }
  if (task.enabled === false) {
    return <Tag icon={<PauseCircleOutlined />}>已暂停</Tag>;
  }
  return <Tag color="green" icon={<CheckCircleOutlined />}>已启用</Tag>;
}

function describeSchedule(schedule: ScheduledTaskSchedule) {
  if (!schedule) return '未设置';
  if (schedule.kind === 'daily') return `每天 ${schedule.at}`;
  if (schedule.kind === 'weekly') return `每${WEEKDAYS[Number(schedule.weekday) || 0]} ${schedule.at}`;
  if (schedule.kind === 'cron') return schedule.expression ? `Cron: ${schedule.expression}` : 'Cron';
  const parts: string[] = [];
  if (schedule.hours) parts.push(`${schedule.hours} 小时`);
  if (schedule.minutes) parts.push(`${schedule.minutes} 分钟`);
  return `每 ${parts.join(' ') || '—'}`;
}

interface TaskEditorModalProps {
  editor: EditorState;
  events: ScheduledTaskEvent[];
  eventOptions: Array<{ value: string; label: string; disabled: boolean }>;
  selectedEvent: ScheduledTaskEvent | null;
  paramFields: ActivityParamField[];
  accountOptions: ActivityParamOption[];
  probe: ActivityProbeResult | null;
  probing: boolean;
  preview: { label: string; nextRunAt: number } | null;
  previewError: string;
  saving: boolean;
  submitError: string;
  scheduleSurfaceRef: React.RefObject<HTMLDivElement>;
  onSwitchScheduleSurface: ReturnType<typeof useSurfaceSwitch<HTMLDivElement>>['switchSurface'];
  onChangeEditor: React.Dispatch<React.SetStateAction<EditorState>>;
  onResetProbe: () => void;
  onProbe: () => void;
  onCancel: () => void;
  onSubmit: () => void;
}

function TaskEditorModal({
  editor,
  events,
  eventOptions,
  selectedEvent,
  paramFields,
  accountOptions,
  probe,
  probing,
  preview,
  previewError,
  saving,
  submitError,
  scheduleSurfaceRef,
  onSwitchScheduleSurface,
  onChangeEditor,
  onResetProbe,
  onProbe,
  onCancel,
  onSubmit
}: TaskEditorModalProps) {
  const canSave = Boolean(selectedEvent && selectedEvent.available !== false && preview && !previewError);

  return (
    <Modal
      open={editor.open}
      title={editor.editing ? '编辑计划任务' : '新建计划任务'}
      width="min(760px, calc(100vw - 24px))"
      footer={null}
      onCancel={saving ? undefined : onCancel}
      destroyOnClose
    >
      <div className="scheduled-tasks-modal-body">
        {submitError ? <InlineNote tone="error">{submitError}</InlineNote> : null}

        <SettingSection
          title="基础配置"
          description="选择定时触发的事件与展示名称。"
        >
          <SettingRow
            title="执行事件"
            description={selectedEvent?.description || '决定定时触发时执行的具体作业。'}
            htmlFor="st-event"
            control={(
              <Select
                id="st-event"
                style={{ width: '100%' }}
                value={editor.eventId || undefined}
                placeholder="选择要定时执行的事件"
                options={eventOptions}
                onChange={(value) => {
                  const event = events.find((item) => item.id === value) || null;
                  onResetProbe();
                  onChangeEditor((prev) => ({
                    ...prev,
                    eventId: value,
                    activityParams: {},
                    name: prev.editing ? prev.name : (event ? event.label : prev.name)
                  }));
                }}
              />
            )}
          />
          <SettingRow
            title="任务名称"
            description="留空时自动沿用事件名称。"
            htmlFor="st-name"
            control={(
              <Input
                id="st-name"
                value={editor.name}
                placeholder="留空则用事件名"
                onChange={(event) => onChangeEditor((prev) => ({ ...prev, name: event.target.value }))}
              />
            )}
          />
          <SettingRow
            title="任务状态"
            description="暂停后保留配置，但不按调度自动触发。"
            htmlFor="st-enabled"
            control={(
              <Switch
                id="st-enabled"
                checked={editor.enabled}
                checkedChildren="启用"
                unCheckedChildren="暂停"
                onChange={(checked) => onChangeEditor((prev) => ({ ...prev, enabled: checked }))}
              />
            )}
          />
        </SettingSection>

        <Reveal open={selectedEvent?.kind === 'custom'}>
          <SettingSection
            title="命令参数"
            description="命令以服务进程身份在宿主环境执行。"
          >
            <SettingRow
              title="执行命令"
              description="支持多行脚本或单行 CLI 命令。"
              htmlFor="st-command"
              layout="stacked"
              control={(
                <Input.TextArea
                  id="st-command"
                  rows={3}
                  value={editor.command}
                  placeholder="例如：echo hello"
                  onChange={(event) => onChangeEditor((prev) => ({ ...prev, command: event.target.value }))}
                />
              )}
            />
            <SettingRow
              title="工作目录"
              description="可选，留空使用服务默认目录。"
              htmlFor="st-cwd"
              control={(
                <Input
                  id="st-cwd"
                  value={editor.cwd}
                  placeholder="例如：/srv/aih"
                  onChange={(event) => onChangeEditor((prev) => ({ ...prev, cwd: event.target.value }))}
                />
              )}
            />
          </SettingSection>
        </Reveal>

        <Reveal open={selectedEvent?.kind === 'activity' || selectedEvent?.kind === 'plugin'}>
          {selectedEvent ? (
            <SettingSection
              title={selectedEvent.kind === 'plugin' ? '插件任务参数' : '活动参数'}
              description={selectedEvent.kind === 'plugin' ? '由插件契约声明，执行时传入插件。' : '限定本次签到或活动作业的账号与类型范围；留空表示不限。'}
            >
              <div className="scheduled-tasks-activity-wrap">
                <ActivityParamFields
                  fields={selectedEvent.kind === 'plugin' ? selectedEvent.params || [] : paramFields}
                  value={editor.activityParams}
                  onChange={(next) => onChangeEditor((prev) => ({ ...prev, activityParams: next }))}
                  accountOptions={accountOptions}
                  probe={probe}
                  probing={probing}
                  onProbe={selectedEvent.supportsProbe ? onProbe : undefined}
                />
              </div>
            </SettingSection>
          ) : null}
        </Reveal>

        <SettingSection
          title="调度周期"
          description="设置触发频率；服务端实时校验表达式并计算下次运行时间。"
          footer={(
            <SaveActionBar
              dirty={canSave}
              saving={saving}
              disabled={!canSave}
              onSave={onSubmit}
              saveLabel={editor.editing ? '保存任务' : '创建任务'}
              cleanSaveLabel={!selectedEvent ? '请选择事件' : previewError ? '暂不可保存' : '正在核对'}
              effectSummary="保存后立即同步到调度器"
              feedback={submitError || undefined}
              feedbackTone={submitError ? 'error' : 'muted'}
              extraActions={(
                <Button disabled={saving} onClick={onCancel}>取消</Button>
              )}
            />
          )}
        >
          <SettingRow
            title="触发规则"
            description="支持每天、每周、固定间隔或 5 段 Cron 表达式。"
            layout="stacked"
            control={(
              <div className="scheduled-tasks-schedule-control">
                <Space size={8} wrap>
                  <Select
                    style={{ width: 132 }}
                    value={editor.scheduleKind}
                    onChange={(value) => {
                      const kindOrder = ['daily', 'weekly', 'interval', 'cron'] as const;
                      onSwitchScheduleSurface(() => {
                        onChangeEditor((prev) => ({ ...prev, scheduleKind: value }));
                      }, {
                        current: editor.scheduleKind,
                        next: value,
                        direction: resolveOrderedDirection(kindOrder, editor.scheduleKind, value)
                      });
                    }}
                    options={[
                      { value: 'daily', label: '每天' },
                      { value: 'weekly', label: '每周' },
                      { value: 'interval', label: '按间隔' },
                      { value: 'cron', label: 'Cron 表达式' }
                    ]}
                  />
                  <div ref={scheduleSurfaceRef} className="scheduled-tasks-schedule-fields">
                    {editor.scheduleKind === 'weekly' ? (
                      <Select
                        style={{ width: 108 }}
                        value={editor.weekday}
                        onChange={(value) => onChangeEditor((prev) => ({ ...prev, weekday: Number(value) }))}
                        options={WEEKDAYS.map((label, index) => ({ value: index, label }))}
                      />
                    ) : null}
                    {editor.scheduleKind === 'interval' ? (
                      <>
                        <Input
                          type="number"
                          min={0}
                          max={24}
                          style={{ width: 112 }}
                          value={editor.hours}
                          addonAfter="小时"
                          onChange={(event) => onChangeEditor((prev) => ({ ...prev, hours: Number(event.target.value) }))}
                        />
                        <Input
                          type="number"
                          min={0}
                          max={59}
                          style={{ width: 112 }}
                          value={editor.minutes}
                          addonAfter="分钟"
                          onChange={(event) => onChangeEditor((prev) => ({ ...prev, minutes: Number(event.target.value) }))}
                        />
                      </>
                    ) : editor.scheduleKind === 'cron' ? (
                      <Input
                        style={{ width: 240, maxWidth: '100%' }}
                        value={editor.expression}
                        placeholder="分 时 日 月 周，例如 0 20 * * *"
                        onChange={(event) => onChangeEditor((prev) => ({ ...prev, expression: event.target.value }))}
                      />
                    ) : (
                      <TimePicker
                        format="HH:mm"
                        minuteStep={5}
                        value={dayjs(editor.at, 'HH:mm')}
                        onChange={(value) => onChangeEditor((prev) => ({
                          ...prev,
                          at: value ? value.format('HH:mm') : prev.at
                        }))}
                      />
                    )}
                  </div>
                </Space>
                {previewError ? (
                  <InlineNote tone="error">{previewError}</InlineNote>
                ) : preview ? (
                  <div className="scheduled-tasks-preview">
                    {preview.label} · 下次运行 {formatTime(preview.nextRunAt)}
                  </div>
                ) : null}
              </div>
            )}
          />
        </SettingSection>
      </div>
    </Modal>
  );
}

interface TaskScope {
  scopePluginId?: string;
  scopeEventId?: string;
  autoCreate?: boolean;
}

export default function ScheduledTasks(props: TaskScope = {}) {
  const { scope } = useSettingsScope();
  return <DeviceTasks key={JSON.stringify([scope.generation, props.scopePluginId, props.scopeEventId])} {...props} />;
}

interface ScheduledTasksCache {
  versionedEdits: boolean;
  tasks: ScheduledTask[];
  events: ScheduledTaskEvent[];
  records: ScheduledTaskRecord[];
  recordTotal: number;
  schedulerRunning: boolean;
}

function DeviceTasks({ scopePluginId, scopeEventId, autoCreate = false }: TaskScope) {
  const { target, isCurrent } = useDeviceOperationScope();
  const deviceScope = useActiveDeviceScope();
  const cacheKey = `scheduled-tasks:${scopePluginId || ''}:${scopeEventId || ''}`;
  const initialCache = useRef<ScheduledTasksCache | undefined>(
    readRouteSnapshot<ScheduledTasksCache>(deviceScope, cacheKey)
  ).current;
  const api = useMemo(() => scheduledTasksAPI(target), [target]);
  const [versionedEdits, setVersionedEdits] = useState(() => Boolean(initialCache?.versionedEdits));
  const [autoOpened,setAutoOpened]=useState(false);
  const [loading, setLoading] = useState(() => !initialCache);
  const [refreshing, setRefreshing] = useState(false);
  const [tasks, setTasks] = useState<ScheduledTask[]>(() => initialCache?.tasks ?? []);
  const [events, setEvents] = useState<ScheduledTaskEvent[]>(() => initialCache?.events ?? []);
  const [records, setRecords] = useState<ScheduledTaskRecord[]>(() => initialCache?.records ?? []);
  const [recordDays, setRecordDays] = useState(7);
  const [recordPage, setRecordPage] = useState(1);
  const [recordPageSize, setRecordPageSize] = useState(20);
  const [recordTotal, setRecordTotal] = useState(() => initialCache?.recordTotal ?? 0);
  const [schedulerRunning, setSchedulerRunning] = useState(() => Boolean(initialCache?.schedulerRunning));
  const [taskFilter, setTaskFilter] = useState<TaskFilter>('all');
  const [searchText, setSearchText] = useState('');
  const [loadError, setLoadError] = useState('');
  const [editor, setEditor] = useState<EditorState>(EMPTY_EDITOR);
  const [savingEditor, setSavingEditor] = useState(false);
  const [editorError, setEditorError] = useState('');
  const [busyId, setBusyId] = useState('');
  const { surfaceRef: tasksSurfaceRef, switchSurface: switchTasksSurface } = useSurfaceSwitch<HTMLDivElement>();
  const { surfaceRef: recordsSurfaceRef, switchSurface: switchRecordsSurface } = useSurfaceSwitch<HTMLDivElement>();
  const { surfaceRef: scheduleSurfaceRef, switchSurface: switchScheduleSurface } = useSurfaceSwitch<HTMLDivElement>();

  const latest = useRef(0);
  const hasLoadedRef = useRef(Boolean(initialCache));
  const load = useCallback(async (options?: { silent?: boolean }) => {
    if (!isCurrent()) return;
    const request = ++latest.current;
    if (!hasLoadedRef.current) {
      setLoading(true);
    } else if (!options?.silent) {
      setRefreshing(true);
    }
    setLoadError('');
    try {
      const [tasksResponse, recordsResponse] = await Promise.all([
        api.list(),
        scopePluginId ? Promise.resolve({records:[],total:0}) : api.records(recordDays, '', {
          limit: recordPageSize,
          offset: (recordPage - 1) * recordPageSize
        })
      ]);
      if (request !== latest.current || !isCurrent()) return;
      if (!Array.isArray(tasksResponse.tasks) || !Array.isArray(tasksResponse.events) || !Array.isArray(recordsResponse.records)) {
        throw new Error('计划任务或记录不完整，请重新读取。');
      }
      hasLoadedRef.current = true;
      const nextVersioned = tasksResponse.versionedEdits === true;
      setVersionedEdits(nextVersioned);
      const nextEvents=(tasksResponse.events || []).filter(event=>!scopePluginId || (event.pluginId===scopePluginId && (!scopeEventId || event.id===scopeEventId)));
      const eventIds=new Set(nextEvents.map(event=>event.id));
      const nextTasks=(tasksResponse.tasks || []).filter(task=>!scopePluginId || eventIds.has(task.eventId));
      const nextRunning = Boolean(tasksResponse.schedulerRunning);
      const nextRecords = Array.isArray(recordsResponse.records) ? recordsResponse.records : [];
      const nextTotal = Number(recordsResponse.total || 0);
      setTasks(nextTasks);
      setEvents(nextEvents);
      setSchedulerRunning(nextRunning);
      setRecords(nextRecords);
      setRecordTotal(nextTotal);
      writeRouteSnapshot<ScheduledTasksCache>(deviceScope, cacheKey, {
        versionedEdits: nextVersioned,
        tasks: nextTasks,
        events: nextEvents,
        records: nextRecords,
        recordTotal: nextTotal,
        schedulerRunning: nextRunning,
      });
    } catch (_error) {
      if (request !== latest.current || !isCurrent()) return;
      setLoadError(_error instanceof Error ? _error.message : '读取计划任务失败，请重新读取。');
    } finally {
      if (request === latest.current) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, [api, cacheKey, deviceScope, isCurrent, recordDays, recordPage, recordPageSize, scopePluginId, scopeEventId]);

  useEffect(() => {
    void load();
    return () => { latest.current++; };
  }, [load]);

  useEffect(() => {
    const handleTaskCompleted = () => {
      void load({ silent: true });
    };
    window.addEventListener('aih:webui-task-completed', handleTaskCompleted);
    return () => window.removeEventListener('aih:webui-task-completed', handleTaskCompleted);
  }, [load]);

  useEffect(() => {
    if (!tasks.some(task => task.running) || loading || refreshing || loadError) return;
    const timer = window.setTimeout(() => void load({ silent: true }), 2000);
    return () => window.clearTimeout(timer);
  }, [tasks, loading, refreshing, loadError, load]);

  const eventOptions = useMemo(() => (
    events.map((event) => ({
      value: event.id,
      label: event.available === false ? `${event.label}（当前不可用）` : event.label,
      disabled: event.available === false
    }))
  ), [events]);

  const selectedEvent = useMemo(
    () => events.find((event) => event.id === editor.eventId) || null,
    [editor.eventId, events]
  );

  const taskStats = useMemo(() => {
    let enabled = 0;
    let paused = 0;
    let running = 0;
    let failed = 0;
    let partial = 0;
    for (const task of tasks) {
      if (task.enabled === false) paused += 1;
      else enabled += 1;
      if (task.running) running += 1;
      if (isFailedStatus(task.lastStatus)) failed += 1;
      if (isPartialStatus(task.lastStatus)) partial += 1;
    }
    return { total: tasks.length, enabled, paused, running, failed, partial };
  }, [tasks]);

  const filteredTasks = useMemo(() => {
    const keyword = searchText.trim().toLowerCase();
    return tasks.filter((task) => {
      if (taskFilter === 'enabled' && task.enabled === false) return false;
      if (taskFilter === 'paused' && task.enabled !== false) return false;
      if (taskFilter === 'running' && !task.running) return false;
      if (taskFilter === 'failed' && !isFailedStatus(task.lastStatus)) return false;
      if (taskFilter === 'partial' && !isPartialStatus(task.lastStatus)) return false;
      if (!keyword) return true;
      return `${task.name} ${task.eventLabel} ${describeSchedule(task.schedule)}`.toLowerCase().includes(keyword);
    });
  }, [tasks, taskFilter, searchText]);

  const [probe, setProbe] = useState<ActivityProbeResult | null>(null);
  const [probing, setProbing] = useState(false);
  const probeRequest = useRef(0);
  const [activity, setActivity] = useState<{
    event: string; fields: ActivityParamField[]; accounts: ActivityParamOption[]; error?: string;
  }>();
  const activityEvent = editor.open && selectedEvent?.kind === 'activity' ? selectedEvent : null;
  const provider = activityEvent?.provider;
  const actionId = activityEvent?.actionId;
  useEffect(() => {
    setActivity(undefined);
    probeRequest.current++;
    setProbing(false);
    if (!provider || !actionId) return;
    let cancelled = false;
    void Promise.all([api.accounts(), api.params(provider, actionId)]).then(([list, result]) => {
      if (cancelled || !isCurrent()) return;
      if (!Array.isArray(list.accounts) || !Array.isArray(result.params) || (list.hydrating && !list.accounts.length)) {
        throw new Error('账号目录或参数未就绪');
      }
      const accounts = list.accounts.filter(row => row.provider === provider && row.accountRef).map(row => ({
        value: row.accountRef, label: getAccountPrimaryLabel(row), description: getAccountSecondaryLabel(row)
      }));
      setActivity({ event: editor.eventId, fields: result.params, accounts });
    }).catch(() => {
      if (!cancelled && isCurrent()) setActivity({ event: editor.eventId, accounts: [], fields: [], error: '账号范围读取失败，未默认选择全部，请重新打开任务。' });
    });
    return () => { cancelled = true; };
  }, [api, isCurrent, editor.eventId, provider, actionId]);

  const handleProbe = async () => {
    if (!provider || !actionId || !isCurrent() || probing) return;
    const id = ++probeRequest.current;
    setProbing(true);
    try {
      const result = await api.probe(provider, actionId);
      if (id !== probeRequest.current || !isCurrent()) return;
      setProbe(result);
      if (!result.kinds?.length) message.info('探测完成：当前没有可领类型');
    } catch (error) {
      if (id === probeRequest.current && isCurrent()) message.error(error instanceof Error ? error.message : '探测失败');
    } finally {
      if (id === probeRequest.current && isCurrent()) setProbing(false);
    }
  };

  const schedule = useMemo<ScheduledTaskSchedule>(() => editor.scheduleKind === 'interval'
    ? { kind: 'interval', hours: Number(editor.hours) || 0, minutes: Number(editor.minutes) || 0 }
    : editor.scheduleKind === 'weekly'
      ? { kind: 'weekly', weekday: Number(editor.weekday), at: editor.at }
      : editor.scheduleKind === 'cron'
        ? { kind: 'cron', expression: editor.expression.trim() }
        : { kind: 'daily', at: editor.at },
  [editor.scheduleKind, editor.hours, editor.minutes, editor.weekday, editor.at, editor.expression]);
  const [checked, setChecked] = useState<{
    schedule: ScheduledTaskSchedule; preview?: { label: string; nextRunAt: number }; error?: string;
  }>();
  useEffect(() => {
    setChecked(undefined);
    if (!editor.open) return;
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      try {
        const result = await api.preview(schedule);
        if (cancelled || !isCurrent()) return;
        if (!result.nextRunAt || !result.label) throw new Error('未收到有效的下次运行时间。');
        setChecked({ schedule, preview: { label: result.label, nextRunAt: result.nextRunAt } });
      } catch (error) {
        if (!cancelled && isCurrent()) setChecked({ schedule, error: error instanceof Error ? error.message : '调度校验失败' });
      }
    }, 200);
    return () => { cancelled = true; window.clearTimeout(timer); };
  }, [api, isCurrent, editor.open, schedule]);
  const options = activity?.event === editor.eventId ? activity : undefined;
  const preview = checked?.schedule === schedule && (!activityEvent || options) ? checked.preview ?? null : null;
  const previewError = options?.error || (checked?.schedule === schedule && checked.error) || '';

  const [recordsTask, setRecordsTask] = useState<ScheduledTask | null>(null);
  const [taskRecords, setTaskRecords] = useState<ScheduledTaskRecord[]>([]);
  const [taskRecordsLoading, setTaskRecordsLoading] = useState(false);
  const [taskRecordsPage, setTaskRecordsPage] = useState(1);
  const [taskRecordsPageSize, setTaskRecordsPageSize] = useState(10);
  const [taskRecordsTotal, setTaskRecordsTotal] = useState(0);

  const detailRequest = useRef(0);
  const loadTaskRecords = useCallback(async (
    task: ScheduledTask,
    page: number,
    pageSize: number
  ) => {
    const id = ++detailRequest.current;
    setTaskRecords([]);
    setTaskRecordsLoading(true);
    try {
      const result = await api.records(recordDays, task.id, {
        limit: pageSize,
        offset: (page - 1) * pageSize
      });
      if (detailRequest.current !== id || !isCurrent()) return;
      setTaskRecords(Array.isArray(result.records) ? result.records : []);
      setTaskRecordsTotal(Number(result.total || 0));
    } catch (_error) {
      if (detailRequest.current !== id || !isCurrent()) return;
      setTaskRecords([]);
      setTaskRecordsTotal(0);
      message.error('读取该任务的执行记录失败');
    } finally {
      if (detailRequest.current === id) setTaskRecordsLoading(false);
    }
  }, [api, isCurrent, recordDays]);

  const openTaskRecords = useCallback(async (task: ScheduledTask) => {
    setRecordsTask(task);
    setTaskRecordsPage(1);
    await loadTaskRecords(task, 1, taskRecordsPageSize);
  }, [loadTaskRecords, taskRecordsPageSize]);

  const openCreate = () => {
    const first = events.find((event) => event.available !== false) || null;
    setProbe(null);
    setEditorError('');
    setEditor({
      ...EMPTY_EDITOR,
      open: true,
      eventId: first ? first.id : '',
      name: first ? first.label : '',
      enabled: scopePluginId ? false : EMPTY_EDITOR.enabled
    });
  };

  useEffect(()=>{
    if(!autoCreate || autoOpened || loading || loadError || !events.length) return;
    setAutoOpened(true);
    if(!tasks.length && events.some(event=>event.available!==false)) openCreate();
  },[autoCreate,autoOpened,loading,loadError,events,tasks.length]);

  const openEdit = (task: ScheduledTask) => {
    const schedule = task.schedule || { kind: 'daily', at: '20:00' };
    const rawParams = task.eventParams || {};
    const activityParams: Record<string, unknown> = {};
    for (const [key, value] of Object.entries(rawParams)) {
      if (task.eventId === 'custom-command' && (key === 'command' || key === 'cwd')) continue;
      activityParams[key] = value;
    }
    setProbe(null);
    setEditorError('');
    setEditor({
      open: true,
      editing: task,
      eventId: task.eventId,
      name: task.name,
      command: String(rawParams.command || ''),
      cwd: String(rawParams.cwd || ''),
      activityParams,
      scheduleKind: schedule.kind,
      at: schedule.at || '20:00',
      weekday: Number(schedule.weekday ?? 1),
      hours: Number(schedule.hours ?? 6),
      minutes: Number(schedule.minutes ?? 0),
      expression: schedule.expression || '0 20 * * *',
      enabled: task.enabled !== false
    });
  };

  const buildActivityEventParams = () => {
    const params: Record<string, unknown> = {};
    if (selectedEvent?.kind === 'plugin') {
      for (const field of selectedEvent.params || []) {
        if (field.type === 'boolean' && field.required) params[field.key] = false;
      }
    }
    for (const [key, value] of Object.entries(editor.activityParams)) {
      if (value === undefined || value === null || value === '') continue;
      if (Array.isArray(value) && value.length === 0) continue;
      params[key] = value;
    }
    return params;
  };

  const submitEditor = async () => {
    if (!isCurrent() || savingEditor || !selectedEvent || selectedEvent.available === false || !preview || previewError) return;
    if (editor.editing && !versionedEdits) {
      setEditorError('请先更新 Server，旧版本无法防止已删除的任务被重新创建。');
      return;
    }
    const eventParams = selectedEvent?.kind === 'custom'
      ? { command: editor.command.trim(), ...(editor.cwd.trim() ? { cwd: editor.cwd.trim() } : {}) }
      : selectedEvent?.kind === 'activity' || selectedEvent?.kind === 'plugin'
        ? buildActivityEventParams()
        : {};
    setSavingEditor(true);
    setEditorError('');
    try {
      await api.save({
        ...(editor.editing ? { id: editor.editing.id, expectedUpdatedAt: editor.editing.updatedAt } : {}),
        name: editor.name.trim() || (selectedEvent ? selectedEvent.label : ''),
        eventId: editor.eventId,
        eventParams,
        schedule,
        enabled: editor.enabled
      });
      if (!isCurrent()) return;
      setEditor(EMPTY_EDITOR);
      message.success('计划任务已保存');
      void load();
    } catch (error) {
      if (isCurrent()) setEditorError(error instanceof Error ? `保存失败：${error.message}` : '保存失败');
    } finally {
      setSavingEditor(false);
    }
  };

  const mutate = async (task: ScheduledTask, operation: () => Promise<unknown>, feedback?: string) => {
    if (busyId || !isCurrent()) return;
    setBusyId(task.id);
    try {
      await operation();
      if (feedback && isCurrent()) message.success(feedback);
    } catch (error) {
      if (isCurrent()) message.error(error instanceof Error ? error.message : '操作失败，请重新读取。');
    } finally {
      if (isCurrent()) { await load(); setBusyId(''); }
    }
  };

  const taskColumns: ColumnsType<ScheduledTask> = [
    {
      title: '任务',
      dataIndex: 'name',
      render: (_value, task) => (
        <div className="scheduled-tasks-name">
          <strong>{task.name}</strong>
          <span>{task.eventLabel}</span>
        </div>
      )
    },
    {
      title: '调度',
      width: 132,
      render: (_value, task) => <span className="scheduled-tasks-mono">{describeSchedule(task.schedule)}</span>
    },
    {
      title: '状态',
      width: 128,
      render: (_value, task) => (
        <div className="scheduled-tasks-state-cell">
          <Switch
            size="small"
            checked={task.enabled !== false}
            aria-label={`启用任务 ${task.name}`}
            disabled={!!busyId}
            onChange={(checked) => void mutate(task, () => api.toggle(task.id, checked))}
          />
          {taskStateTag(task)}
        </div>
      )
    },
    {
      title: '下次运行',
      width: 126,
      render: (_value, task) => (
        <Tooltip title={task.enabled === false ? '任务已暂停' : formatFullTime(task.nextRunAt)}>
          <span className={`scheduled-tasks-mono${task.enabled === false ? ' scheduled-tasks-muted' : ''}`}>
            {task.enabled === false ? '已暂停' : formatTime(task.nextRunAt)}
          </span>
        </Tooltip>
      )
    },
    {
      title: '上次运行',
      width: 216,
      render: (_value, task) => (
        <Tooltip title={task.lastRunAt ? `${formatFullTime(task.lastRunAt)}${task.lastSummary ? `\n${task.lastSummary}` : ''}` : '尚未运行'}>
          <div className="scheduled-tasks-last-run">
            <span className="scheduled-tasks-mono">{formatTime(task.lastRunAt)}</span>
            {task.lastStatus ? recordStatusTag(task.lastStatus) : null}
          </div>
        </Tooltip>
      )
    },
    {
      title: '操作',
      width: 248,
      render: (_value, task) => (
        <Space size={4}>
          <Button
            size="small"
            title="立即执行"
            disabled={task.running || !!busyId}
            onClick={() => void mutate(task, () => api.run(task.id), '已受理，请在运行记录中查看结果。')}
          >
            执行
          </Button>
          <Button size="small" onClick={() => void openTaskRecords(task)}>记录</Button>
          <Button size="small" disabled={task.running || !!busyId || !versionedEdits} onClick={() => openEdit(task)}>编辑</Button>
          <Popconfirm title="删除该计划任务？" onConfirm={() => mutate(task, () => api.remove(task.id), '已删除')}>
            <Button size="small" disabled={task.running || !!busyId} danger>删除</Button>
          </Popconfirm>
        </Space>
      )
    }
  ];

  const recordColumns: ColumnsType<ScheduledTaskRecord> = [
    {
      title: '时间',
      width: 130,
      render: (_value: unknown, row: ScheduledTaskRecord) => (
        <Tooltip title={formatFullTime(row.startedAt)}>
          <span className="scheduled-tasks-mono">{formatTime(row.startedAt)}</span>
        </Tooltip>
      )
    },
    { title: '任务', dataIndex: 'taskName', width: 192, ellipsis: true },
    { title: '事件', dataIndex: 'eventLabel', width: 216, ellipsis: true },
    { title: '触发', width: 72, render: (_value: unknown, row: ScheduledTaskRecord) => (row.trigger === 'schedule' ? '定时' : '手动') },
    { title: '结果', width: 104, render: (_value: unknown, row: ScheduledTaskRecord) => recordStatusTag(row.status) },
    {
      title: '摘要',
      render: (_value, row) => (
        <span className="scheduled-tasks-summary">
          {recordSummaryText(row)}
        </span>
      )
    }
  ];

  return (
    <PageScaffold
      ghost
      code="SCHEDULE"
      className="scheduled-tasks-page"
      title={scopePluginId ? "此操作的定时任务" : "计划任务"}
      subTitle={scopePluginId ? "选择执行账号、触发时间及启用状态；只管理当前插件动作。" : "统一编排定时活动签到与自动化命令，并跟踪执行结果。"}
      extra={(
        <Space size={8} wrap>
          <SettingStatusTag
            status={schedulerRunning ? 'applied' : 'unset'}
            label={schedulerRunning ? '调度器运行中' : '调度器未启动'}
            compact
          />
          <Button icon={<ReloadOutlined />} onClick={() => void load()} loading={loading || refreshing}>刷新</Button>
          <Button type="primary" icon={<PlusOutlined />} disabled={loading || !!loadError || !eventOptions.some(row => !row.disabled)} onClick={openCreate}>新建计划任务</Button>
        </Space>
      )}
    >
      {!loading && !loadError && !versionedEdits && tasks.length > 0 && <InlineNote>旧版 Server 无法核对任务变更，请更新后再编辑。</InlineNote>}
      <div className="scheduled-tasks-kpi-bar hud-panel hud-panel--sm" aria-label="计划任务概览">
        <div className="scheduled-tasks-kpi-cell">
          <span>全部任务</span>
          <strong><AnimatedValue>{taskStats.total}</AnimatedValue></strong>
        </div>
        <div className="scheduled-tasks-kpi-cell scheduled-tasks-kpi-cell--ok">
          <span>启用</span>
          <strong><AnimatedValue>{taskStats.enabled}</AnimatedValue></strong>
        </div>
        <div className="scheduled-tasks-kpi-cell">
          <span>暂停</span>
          <strong><AnimatedValue>{taskStats.paused}</AnimatedValue></strong>
        </div>
        <div className="scheduled-tasks-kpi-cell scheduled-tasks-kpi-cell--info">
          <span>运行中</span>
          <strong><AnimatedValue>{taskStats.running}</AnimatedValue></strong>
        </div>
        <div className="scheduled-tasks-kpi-cell scheduled-tasks-kpi-cell--warn">
          <span>部分成功</span>
          <strong><AnimatedValue>{taskStats.partial}</AnimatedValue></strong>
        </div>
        <div className="scheduled-tasks-kpi-cell scheduled-tasks-kpi-cell--err">
          <span>最近失败</span>
          <strong><AnimatedValue>{taskStats.failed}</AnimatedValue></strong>
        </div>
      </div>

      {loadError ? (
        <InlineNote
          tone="error"
          style={{ marginBottom: 16 }}
          action={<Button size="small" type="link" onClick={() => void load()}>重试</Button>}
        >
          {loadError}
        </InlineNote>
      ) : null}

      <SectionCard
        title="任务列表"
        extra={(
          <div className="scheduled-tasks-filters">
            <Segmented
              size="small"
              value={taskFilter}
              onChange={(value) => {
                const nextFilter = value as TaskFilter;
                const filterOrder: readonly TaskFilter[] = ['all', 'enabled', 'paused', 'running', 'partial', 'failed'];
                switchTasksSurface(() => setTaskFilter(nextFilter), {
                  slot: 'taskFilter',
                  current: taskFilter,
                  next: nextFilter,
                  direction: resolveOrderedDirection(filterOrder, taskFilter, nextFilter)
                });
              }}
              options={[
                { label: `全部 ${taskStats.total}`, value: 'all' },
                { label: `启用 ${taskStats.enabled}`, value: 'enabled' },
                { label: `暂停 ${taskStats.paused}`, value: 'paused' },
                { label: `运行中 ${taskStats.running}`, value: 'running' },
                { label: `部分成功 ${taskStats.partial}`, value: 'partial' },
                { label: `失败 ${taskStats.failed}`, value: 'failed' }
              ]}
            />
            <Input
              allowClear
              size="small"
              value={searchText}
              onChange={(event) => setSearchText(event.target.value)}
              placeholder="筛选名称或事件"
              className="scheduled-tasks-search"
            />
          </div>
        )}
      >
        <div ref={tasksSurfaceRef}>
          {loadError ? null : loading && tasks.length === 0 ? (
            <HudSkeleton variant="table" count={5} columns={6} label="正在读取计划任务" />
          ) : tasks.length === 0 ? (
            <HudStateView
              compact
              code="NO_SCHEDULES"
              title="还没有计划任务"
              description="配置按日、按周、固定间隔或 Cron 触发的自动作业。"
            />
          ) : filteredTasks.length === 0 ? (
            <HudStateView
              compact
              code="NO_MATCH"
              title="当前筛选下无任务"
              description="清空状态或关键词筛选即可查看全部任务。"
              extra={(
                <Button
                  onClick={() => {
                    switchTasksSurface(() => {
                      setTaskFilter('all');
                      setSearchText('');
                    }, {
                      slot: 'taskFilter',
                      current: taskFilter,
                      next: 'all',
                      direction: 'backward'
                    });
                  }}
                >
                  重置筛选
                </Button>
              )}
            />
          ) : (
            <ListTable<ScheduledTask>
              rowKey="id"
              size="small"
              tableLayout="fixed"
              scroll={{ x: 1080 }}
              loading={loading || refreshing}
              dataSource={filteredTasks}
              columns={taskColumns as unknown as ProColumns<ScheduledTask>[]}
              pagination={{ pageSizeOptions: [10, 20, 50], showTotal: (total) => `共 ${total} 个任务` }}
            />
          )}
        </div>
      </SectionCard>

      {!scopePluginId ? <SectionCard
        title="运行记录"
        extra={(
          <Space size={8} wrap>
            <span className="scheduled-tasks-hint">最多保留 7 天 · 800 条</span>
            <Select
              size="small"
              value={recordDays}
              style={{ width: 112 }}
              onChange={(value) => {
                const nextDays = Number(value);
                const dayOrder = [1, 3, 7] as const;
                switchRecordsSurface(() => {
                  setRecordDays(nextDays);
                  setRecordPage(1);
                }, {
                  slot: 'recordDays',
                  current: recordDays,
                  next: nextDays,
                  direction: resolveOrderedDirection(dayOrder, recordDays as 1 | 3 | 7, nextDays as 1 | 3 | 7)
                });
              }}
              options={[
                { value: 1, label: '最近 1 天' },
                { value: 3, label: '最近 3 天' },
                { value: 7, label: '最近 7 天' }
              ]}
            />
          </Space>
        )}
      >
        <div ref={recordsSurfaceRef}>
          {loadError ? null : loading && records.length === 0 ? (
            <HudSkeleton variant="table" count={4} columns={6} label="正在读取运行记录" />
          ) : records.length === 0 ? (
            <HudStateView compact code="NO_LOGS" title={`最近 ${recordDays} 天暂无运行记录`} />
          ) : (
            <ListTable<ScheduledTaskRecord>
              rowKey="id"
              size="small"
              tableLayout="fixed"
              scroll={{ x: 1000 }}
              loading={loading || refreshing}
              dataSource={records}
              columns={recordColumns as unknown as ProColumns<ScheduledTaskRecord>[]}
              pagination={{
                current: recordPage,
                pageSize: recordPageSize,
                total: recordTotal,
                pageSizeOptions: [20, 50, 100],
                showTotal: (total) => `共 ${total} 条记录`,
                onChange: (page, pageSize) => {
                  switchRecordsSurface(() => {
                    setRecordPage(page);
                    if (pageSize !== recordPageSize) setRecordPageSize(pageSize);
                  }, {
                    direction: page > recordPage ? 'forward' : page < recordPage ? 'backward' : 'neutral'
                  });
                }
              }}
            />
          )}
        </div>
      </SectionCard> : null}

      <TaskEditorModal
        editor={editor}
        events={events}
        eventOptions={eventOptions}
        selectedEvent={selectedEvent}
        paramFields={options?.fields.length ? options.fields : selectedEvent?.params || []}
        accountOptions={options?.accounts || []}
        probe={probe}
        probing={probing}
        preview={preview}
        previewError={previewError}
        saving={savingEditor}
        submitError={editorError}
        scheduleSurfaceRef={scheduleSurfaceRef}
        onSwitchScheduleSurface={switchScheduleSurface}
        onChangeEditor={setEditor}
        onResetProbe={() => setProbe(null)}
        onProbe={() => void handleProbe()}
        onCancel={() => {
          setEditor(EMPTY_EDITOR);
          setEditorError('');
        }}
        onSubmit={() => void submitEditor()}
      />

      <Modal
        open={Boolean(recordsTask)}
        title={recordsTask ? `执行记录 · ${recordsTask.name}` : '执行记录'}
        footer={null}
        width="min(760px, calc(100vw - 24px))"
        onCancel={() => { detailRequest.current++; setRecordsTask(null); }}
      >
        {taskRecords.length === 0 ? (
          <HudStateView
            compact
            variant={taskRecordsLoading ? 'loading' : 'empty'}
            code={taskRecordsLoading ? 'SYS // LOADING' : 'NO_TASK_LOGS'}
            title={taskRecordsLoading ? '正在读取执行记录…' : `最近 ${recordDays} 天没有执行记录`}
          />
        ) : (
          <ListTable<ScheduledTaskRecord>
            rowKey="id"
            size="small"
            tableLayout="fixed"
            scroll={{ x: 560 }}
            dataSource={taskRecords}
            columns={[
              { title: '时间', width: 130, render: (_value: unknown, row: ScheduledTaskRecord) => <span className="scheduled-tasks-mono">{formatTime(row.startedAt)}</span> },
              { title: '触发', width: 72, render: (_value: unknown, row: ScheduledTaskRecord) => (row.trigger === 'schedule' ? '定时' : '手动') },
              { title: '结果', width: 96, render: (_value: unknown, row: ScheduledTaskRecord) => recordStatusTag(row.status) },
              {
                title: '摘要',
                render: (_value: unknown, row: ScheduledTaskRecord) => (
                  <span className="scheduled-tasks-summary">
                    {recordSummaryText(row)}
                  </span>
                )
              }
            ] as unknown as ProColumns<ScheduledTaskRecord>[]}
            pagination={{
              current: taskRecordsPage,
              pageSize: taskRecordsPageSize,
              total: taskRecordsTotal,
              pageSizeOptions: [10, 20, 50],
              showTotal: (total) => `共 ${total} 条记录`,
              onChange: (page, pageSize) => {
                if (!recordsTask) return;
                setTaskRecordsPage(page);
                if (pageSize !== taskRecordsPageSize) setTaskRecordsPageSize(pageSize);
                void loadTaskRecords(recordsTask, page, pageSize);
              }
            }}
          />
        )}
      </Modal>
    </PageScaffold>
  );
}

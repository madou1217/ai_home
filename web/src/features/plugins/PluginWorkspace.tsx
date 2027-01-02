import { useCallback, useEffect, useMemo, useState } from 'react';
import { Drawer, Input, Modal, Select, Space, Tag, Typography, message, Tabs } from 'antd';
import {
  ApiOutlined,
  AppstoreOutlined,
  BranchesOutlined,
  CloseCircleOutlined,
  DeploymentUnitOutlined,
  DesktopOutlined,
  GlobalOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  MailOutlined,
  ThunderboltOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  WarningOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import AnimatedValue from '@/components/ui/AnimatedValue';
import InlineNote from '@/components/ui/InlineNote';
import HudStateView from '@/components/hud/HudStateView';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { toolkitAPI } from '@/services/api';
import { scheduledTasksAPI } from '@/services/scheduled-tasks';
import { isPluginTargetCurrent } from '@/services/plugin-control-client';
import { history, useLocation } from '@umijs/max';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { useActiveServerContext } from '@/services/server-context';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import PluginAccountActions, { collectPluginActions } from './PluginAccountActions';
import AihPluginInstallModal from './AihPluginInstallModal';
import PluginBusinessFeatures from './PluginBusinessFeatures';
import { retirementInfo } from './plugin-view-retirement';
import { proxyBridgePermissionLines } from './proxy-bridge-permission';
import './AihPluginWorkspace.css';
import type {
  AihPluginDoctorContribution,
  AihPluginDoctorReport,
  AihPluginInstalled,
  AihPluginInstance,
  AihPluginReport, Account, ScheduledTaskEvent, ScheduledTask
} from '@/types';

interface AihPluginGroup {
  pluginId: string;
  versions: AihPluginInstalled[];
  active?: AihPluginInstalled;
  instance?: AihPluginInstance;
  others: AihPluginInstalled[];
}

function compareVersion(left: string, right: string): number {
  return right.localeCompare(left, undefined, { numeric: true, sensitivity: 'base' });
}

export default function PluginWorkspace({ target, openMail }: { target: WebUiTransportTarget; openMail: () => void }) {
  const location = useLocation();
  const server = useActiveServerContext();
  const { confirm, target: boundTarget } = useDeviceOperationScope(target);
  const initialCache = useMemo(
    () => readRouteSnapshot<{ report: AihPluginReport; doctor: AihPluginDoctorReport }>(target.scopeKey, 'plugins'),
    [target.scopeKey]
  );
  const [report, setReport] = useState<AihPluginReport | null>(() => initialCache?.report ?? null);
  const [doctor, setDoctor] = useState<AihPluginDoctorReport | null>(() => initialCache?.doctor ?? null);
  const [busy, setBusy] = useState(() => (initialCache ? '' : 'load'));
  const [loadError,setLoadError] = useState('');
  const [selectedId,setSelectedId] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    return params.get('panel') === 'remote-desktop' ? 'remote-desktop.apps' : (params.get('plugin') || '');
  });
  const [search,setSearch] = useState('');
  const [filter,setFilter] = useState<'all'|'running'|'inactive'>('all');
  const [detailTab,setDetailTab] = useState('features');
  const [diagnosticsOpen,setDiagnosticsOpen] = useState(false);
  const [installOpen, setInstallOpen] = useState(false);
  const [libraryOpen, setLibraryOpen] = useState(false);
  const [invokePluginId, setInvokePluginId] = useState('');
  const [invokeContributionId, setInvokeContributionId] = useState('');
  const [invokeValue, setInvokeValue] = useState('{}');
  const [invokeResult, setInvokeResult] = useState('');
  const [invokeBusy, setInvokeBusy] = useState(false);
  const [activityAccounts,setActivityAccounts] = useState<Account[]>([]);
  const [activityEvents,setActivityEvents] = useState<ScheduledTaskEvent[]>([]);
  const [activityTasks,setActivityTasks] = useState<ScheduledTask[]>([]);
  const [activityLoading,setActivityLoading] = useState(false);
  const [activityError,setActivityError] = useState('');
  const loadActivities = useCallback(async()=>{
    setActivityLoading(true);setActivityError('');
    try {
      const api = scheduledTasksAPI(boundTarget);
      const [accounts,tasks] = await Promise.all([api.accounts(),api.list()]);
      setActivityAccounts(accounts.accounts || []);
      setActivityEvents(tasks.events || []);
      setActivityTasks(tasks.tasks || []);
    } catch(error) {
      setActivityAccounts([]);setActivityEvents([]);setActivityTasks([]);
      setActivityError(error instanceof Error?error.message:'读取插件操作失败');
    } finally {setActivityLoading(false);}
  },[boundTarget]);


  const load = useCallback(async () => {
    setBusy('load');
    setLoadError('');
    try {
      const [nextReport, nextDoctor] = await Promise.all([
        toolkitAPI.getAihPlugins(target),
        toolkitAPI.getAihPluginDoctor(target)
      ]);
      setReport(nextReport);
      setDoctor(nextDoctor);
      writeRouteSnapshot(target.scopeKey, 'plugins', { report: nextReport, doctor: nextDoctor });
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : '插件状态读取失败');
    } finally {
      setBusy('');
    }
  }, [target.scopeKey]);

  useEffect(() => { void load(); }, [load]);
  useEffect(() => {
    const params = new URLSearchParams(location.search);
    const plugin = params.get('panel') === 'remote-desktop'
      ? 'remote-desktop.apps'
      : (params.get('plugin') || '');
    const tab = params.get('tab') === 'diagnostics' ? 'diagnostics' : 'features';
    setSelectedId(plugin);
    setDetailTab(tab);
    setLibraryOpen(false);
  }, [location.search]);
  useEffect(() => { if(doctor?.contributions?.some(item=>item.capability==='account.activity' && item.active)) void loadActivities(); }, [doctor?.revision, loadActivities]);

  const operate = async (action: 'enable' | 'disable' | 'uninstall', input: Record<string, unknown>) => {
    setBusy(action);
    try {
      await toolkitAPI.operateAihPlugin(action, input, target);
      message.success(`AIH 插件${action === 'enable' ? '已启用' : action === 'disable' ? '已停用' : '已卸载'}`);
      await load();
    } catch (error) {
      if (!isPluginTargetCurrent(target)) return;
      message.error(error instanceof Error ? error.message : 'AIH 插件操作失败');
      await load();
    } finally {
      setBusy('');
    }
  };

  const beforeRetirement = async (instance: AihPluginInstance) => {
    if (!instance.enabled || !contributionsFor(instance.pluginId).some(c => c.capability === 'ui' || c.capability === 'ui@1')) return null;
    setBusy('retireInfo');
    try {
      const active = report?.installed?.find(item => item.pluginId === instance.pluginId && item.version === instance.version);
      return await retirementInfo(boundTarget, instance.instanceId, active?.digest);
    } finally {
      setBusy('');
    }
  };

  const confirmDisable = async (instance: AihPluginInstance) => {
    const details = await beforeRetirement(instance);
    confirm({
      title: '停用此插件？',
      content: <>{details}将停止加载该插件的业务能力。网络连接的启停请使用功能页中的连接控制。</>,
      okText: '停用插件', cancelText: '取消',
      onOk: () => operate('disable', { instanceId: instance.instanceId, expectedRevision: report?.revision })
    });
  };

  const confirmEnable = async (plugin: AihPluginInstalled, instance?: AihPluginInstance) => {
    const upgrade = Boolean(instance && instance.version !== plugin.version);
    const inspected = doctor?.installed?.find(item => item.pluginId === plugin.pluginId && item.version === plugin.version && item.digest === plugin.digest);
    const permissions = plugin.permissions ?? inspected?.permissions ?? null;
    const bridgeLines = proxyBridgePermissionLines(permissions?.proxyBridge);
    if (bridgeLines === null) {
      message.warning('无法核对代理桥接权限，请重新探测已安装制品后再启用。');
      return;
    }
    if (!inspected || doctor?.revision !== report?.revision) {
      message.warning('无法核对插件权限，请重新探测后再启用。');
      return;
    }
    const details = upgrade && instance ? await beforeRetirement(instance) : null;
    confirm({
      title: upgrade ? '确认切换插件版本' : '确认启用插件',
      content: (
        <Space direction="vertical" size={8} style={{ width: '100%' }}>
          <Typography.Text strong>{plugin.pluginId}@{plugin.version}</Typography.Text>
          {details}
          {plugin.signature?.status !== 'signed' ? <Typography.Text type="warning">此制品未验证发布者签名，请确认来源可信。</Typography.Text> : null}
          {bridgeLines.length ? <div style={{ maxHeight: 200, overflow: 'auto' }}>
            {bridgeLines.map(line => <Typography.Paragraph key={line} style={{ marginBottom: 4 }}>{line}</Typography.Paragraph>)}
          </div> : null}
          {permissions?.processSnapshot === true ? <Typography.Text>进程快照：允许宿主提供当前用户的进程元数据及有界脱敏命令行；不允许结束进程，也不保证完全去除任意秘密值。</Typography.Text> : null}
            {permissions?.accountRequest === true ? <Typography.Text>账号请求：允许该插件通过宿主使用当前账号的认证请求能力。</Typography.Text> : null}
          <Typography.Text type="secondary">完整权限声明（不包含凭据值）</Typography.Text>
          <pre style={{ maxHeight: 240, overflow: 'auto', whiteSpace: 'pre-wrap', fontSize: 12 }}>{JSON.stringify(permissions || {}, null, 2)}</pre>
          <Typography.Text type="secondary">确认后按所示权限启用当前版本。</Typography.Text>
        </Space>
      ),
      okText: '同意权限并启用',
      cancelText: '取消',
      onOk: () => operate('enable', {
        pluginId: plugin.pluginId,
        version: plugin.version,
        instanceId: instance?.instanceId || plugin.pluginId,
        expectedRevision: report?.revision,
        acceptPermissions: true
      })
    });
  };

  const installed = report?.installed || [];
  const instances = report?.instances || [];
  // 按 pluginId 聚合：当前实例版本作为主卡，旧版本收进折叠区，避免所有版本平铺。
  const groups = useMemo<AihPluginGroup[]>(() => {
    const byId = new Map<string, AihPluginGroup>();
    for (const plugin of installed) {
      const group = byId.get(plugin.pluginId) || { pluginId: plugin.pluginId, versions: [], others: [] };
      if (!group.versions.some((item) => item.version === plugin.version)) {
        group.versions.push(plugin);
      }
      byId.set(plugin.pluginId, group);
    }
    for (const instance of instances) {
      const group = byId.get(instance.pluginId) || { pluginId: instance.pluginId, versions: [], others: [] };
      if (!group.instance || (instance.enabled && !group.instance.enabled)) group.instance = instance;
      byId.set(instance.pluginId, group);
    }
    const result = Array.from(byId.values());
    for (const group of result) {
      group.versions.sort((left, right) => compareVersion(left.version, right.version));
      const activeVersion = group.instance?.version;
      group.active = group.versions.find((item) => item.version === activeVersion) || group.versions[0];
      group.others = group.versions.filter((item) => item.version !== group.active?.version);
    }
    return result.sort((left, right) => left.pluginId.localeCompare(right.pluginId));
  }, [installed, instances]);
  // 同一个插件的多个安装版本会重复列出同一贡献项；目录只展示一份，并优先保留活跃版本。
  const contributionCatalog = useMemo(() => {
    const byKey = new Map<string, AihPluginDoctorContribution>();
    for (const item of doctor?.contributions || []) {
      const key = `${item.pluginId}:${item.contributionId}`;
      const previous = byKey.get(key);
      if (!previous || (item.active && !previous.active)) byKey.set(key, item);
    }
    return Array.from(byKey.values()).sort((left, right) => {
      if (left.active !== right.active) return left.active ? -1 : 1;
      if (left.capability !== right.capability) return left.capability.localeCompare(right.capability);
      return `${left.pluginId}:${left.contributionId}`.localeCompare(`${right.pluginId}:${right.contributionId}`);
    });
  }, [doctor]);
  const contributionsFor = (pluginId: string) => (doctor?.contributions || []).filter((item) => item.pluginId === pluginId);
  const directContributions = (pluginId: string) => contributionsFor(pluginId).filter(item => item.active && !['account.activity', 'ui', 'ui@1'].includes(item.capability));
  const openInvoke = (pluginId: string) => {
    const list = directContributions(pluginId);
    setInvokePluginId(pluginId);
    setInvokeContributionId(list[0]?.contributionId || '');
    setInvokeValue(list[0]?.capability === 'app.instances' ? '{\n  "kind": "list"\n}' : '{\n  "action": "describe"\n}');
    setInvokeResult('');
  };
  const runInvoke = async () => {
    if (!invokeContributionId || !directContributions(invokePluginId).some(item => item.contributionId === invokeContributionId)) return;
    let parsed: unknown = {};
    try {
      parsed = invokeValue.trim() ? JSON.parse(invokeValue) : {};
    } catch {
      message.error('value 必须是合法 JSON');
      return;
    }
    setInvokeBusy(true);
    setInvokeResult('');
    try {
      const result = await toolkitAPI.invokeAihPlugin({
        contributionId: invokeContributionId,
        value: parsed,
        timeoutMs: 120000
      }, target);
      setInvokeResult(JSON.stringify(result.value ?? result, null, 2));
    } catch (error) {
      setInvokeResult(error instanceof Error ? error.message : '调用失败');
    } finally {
      setInvokeBusy(false);
    }
  };
  const signatureLabel = (plugin?: AihPluginInstalled) => plugin?.signature?.status === 'signed' ? '已签名' : plugin?.signature?.status === 'untrusted' ? '签名未验证' : '未签名';
  const issuesForGroup = (group: AihPluginGroup) => (doctor?.issues || []).filter((item) => (
    item.pluginId === group.pluginId
    || (group.instance?.instanceId && item.instanceId === group.instance.instanceId)
  ));
  const stateOf = (group: AihPluginGroup) => group.instance?.enabled
    ? contributionsFor(group.pluginId).some(item=>item.active) ? 'running' : 'inactive'
    : 'inactive';
  const stateText = (group:AihPluginGroup) => {
    if (stateOf(group) === 'running') return '运行中';
    if (group.instance?.enabled) {
      return issuesForGroup(group).length > 0 ? '已隔离' : '待激活';
    }
    return group.instance ? '已停用' : '未启用';
  };
  const displayName = (id:string) => {
    const names:Record<string,string> = {
      'aih.codebuddycn.checkin':'CodeBuddyCN 签到',
      'network.socks-http-bridge':'SOCKS / HTTP 代理桥接',
      'network.tailscale':'Tailscale 网络连接',
      'network.wireguard':'WireGuard 隧道',
      'network.cloudflared':'Cloudflare Tunnel',
      'aih.cert-manager':'证书管理',
      'desktop-commander.multi':'Desktop Commander 多账号',
      'antigravity.apps':'Antigravity 应用',
      'aih.process-manager':'进程管理',
      'remote-desktop.apps':'远程桌面'
    };
    return names[id] || id.split('.').filter(Boolean).slice(-2).join(' · ');
  };
  const category = (id:string) => {
    const capabilities = new Set(contributionsFor(id).map(item=>item.capability));
    return capabilities.has('account.activity')?'账号工具':capabilities.has('app.instances')?'应用管理':id.startsWith('network.')?'网络连接':capabilities.has('scheduled.task')?'自动化':'扩展能力';
  };
  const categoryIcon = (id:string) => {
    const cat = category(id);
    if (cat==='账号工具') return <ThunderboltOutlined/>;
    if (cat==='网络连接') return <GlobalOutlined/>;
    if (cat==='应用管理') return id.toLowerCase().includes('process') || displayName(id).includes('进程') ? <DeploymentUnitOutlined/> : <DesktopOutlined/>;
    if (cat==='自动化') return <BranchesOutlined/>;
    const label = (id + ' ' + displayName(id)).toLowerCase();
    if (label.includes('cert')) return <SafetyCertificateOutlined/>;
    if (label.includes('flow')) return <BranchesOutlined/>;
    return <AppstoreOutlined/>;
  };
  const runningCount = groups.filter(g=>stateOf(g)==='running').length;
  const visibleGroups = groups.filter(g=>(filter==='all'||stateOf(g)===filter) && (!search.trim() || [displayName(g.pluginId),g.pluginId,category(g.pluginId)].join(' ').toLowerCase().includes(search.trim().toLowerCase())));
  const selected = visibleGroups.find(g=>g.pluginId===selectedId) || visibleGroups.find(g=>contributionsFor(g.pluginId).some(c=>c.active && c.capability==='account.activity')) || visibleGroups[0];
  const plugin = selected?.active;
  const instance = selected?.instance;
  const selectedContributions = selected ? contributionsFor(selected.pluginId) : [];
  const hasActivity = selectedContributions.some(item=>item.capability==='account.activity' && item.active);
  const selectedPermissions = plugin?.permissions ?? doctor?.installed?.find(item=>item.pluginId===selected?.pluginId && item.version===plugin?.version)?.permissions ?? null;
  const activeActions = selected ? collectPluginActions(selected.pluginId,activityAccounts,activityEvents,activityTasks) : [];
  const enabled = Boolean(instance?.enabled);
  const issueCount = (doctor?.issues?.length||0)+(doctor?.warnings?.length||0);
  const selectedIssues = selected ? issuesForGroup(selected) : [];
  const selectedWarnings = (doctor?.warnings||[]).filter(item=>(
    item.pluginId===selected?.pluginId
    || (selected?.instance?.instanceId && item.instanceId === selected.instance.instanceId)
  ));
  const selectPluginDiagnostics = (pluginId: string) => {
    const url = new URL(window.location.href);
    url.searchParams.set('plugin', pluginId);
    url.searchParams.set('tab', 'diagnostics');
    url.searchParams.delete('panel');
    url.searchParams.delete('resource');
    history.replace(url.pathname.replace(/^\/ui(?=\/)/, '') + url.search + url.hash);
    setSelectedId(pluginId);
    setDetailTab('diagnostics');
    setDiagnosticsOpen(false);
  };
  const confirmRemove = (item:AihPluginInstalled) => confirm({
    title:'卸载 '+displayName(item.pluginId)+'？', content:<>仅移除此插件的 {item.version} 版本。若有私有数据，将保留在目标设备的 <code>{'<AIH_HOME_DIR>/plugins/state/'}</code> 下。卸载不会释放外部资源。</>, okText:'卸载',okButtonProps:{danger:true},cancelText:'取消',
    onOk:()=>operate('uninstall',{pluginId:item.pluginId,version:item.version,expectedRevision:report?.revision})
  });
  return (
    <section className="aih-plugin-workspace" aria-label="插件管理工作区" data-server-scope={target.scopeKey}>
      <header className="apw-header">
        <div>
          <p className="apw-scope-line">操作设备：<strong>{server.displayName}</strong> · {server.endpoint || target.targetOrigin}</p>
        </div>
        <Space wrap size={8}>
          <Button icon={<MailOutlined />} onClick={openMail}>邮箱通知</Button>
          <Button icon={<ReloadOutlined />} loading={busy==='load'} onClick={()=>{void load();if(hasActivity)void loadActivities();}}>刷新</Button>
          <Button icon={<PlusOutlined/>} type="primary" onClick={()=>setInstallOpen(true)}>安装插件</Button>
        </Space>
      </header>
      <div className="apw-summary hud-panel hud-panel--sm">
        <div><span>已安装</span><strong>{report?<AnimatedValue>{groups.length}</AnimatedValue>:'—'}</strong></div>
        <div><span>运行中</span><strong className={runningCount > 0 ? 'apw-summary-ok' : ''}>{report?<AnimatedValue>{runningCount}</AnimatedValue>:'—'}</strong></div>
        <div><span>未运行</span><strong>{report?<AnimatedValue>{groups.length-runningCount}</AnimatedValue>:'—'}</strong></div>
        <button className="apw-health" type="button" onClick={()=>setDiagnosticsOpen(true)}>
          <span><SafetyCertificateOutlined/> 运行诊断</span><strong className={issueCount?'apw-attention':''}>{doctor?(issueCount?issueCount+' 项待检查':'正常'):'未检查'}</strong>
        </button>
      </div>
      {loadError?<InlineNote tone="error" action={<Button size="small" onClick={()=>void load()}>重试</Button>}>{loadError}</InlineNote>:null}
      {!report && !loadError ? (
        <HudSkeleton variant="split" label="正在读取插件状态" />
      ) : (
      <>
      {!selected ? <div className="apw-mobile-selection"><Button disableDebounce onClick={()=>setLibraryOpen(current=>!current)}>选择插件</Button></div> : null}
      <div className={'apw-layout'+(libraryOpen?' is-library-open':'')}>
        <aside className="apw-library hud-panel hud-panel--sm" id="apw-plugin-library">
          <div className="apw-library-head"><h3>已安装插件</h3><span>{visibleGroups.length} / {groups.length}</span></div>
          <Input aria-label="搜索插件" prefix={<SearchOutlined/>} placeholder="搜索名称或标识" value={search} onChange={e=>setSearch(e.target.value)} allowClear/>
          <div className="apw-filters" aria-label="插件状态筛选">
            {([['all','全部'],['running','运行中'],['inactive','未运行']] as const).map(([key,label])=><button key={key} type="button" className={filter===key?'is-active':''} aria-pressed={filter===key} onClick={()=>setFilter(key)}>{label}</button>)}
          </div>
          <div className="apw-list">
            {visibleGroups.map(group=><button key={group.pluginId} type="button" aria-pressed={selected?.pluginId===group.pluginId} className={'apw-plugin-row'+(selected?.pluginId===group.pluginId?' is-selected':'')} onClick={()=>{const url=new URL(window.location.href);url.searchParams.set('plugin',group.pluginId);url.searchParams.delete('tab');url.searchParams.delete('panel');url.searchParams.delete('resource');history.replace(url.pathname.replace(/^\/ui(?=\/)/,'')+url.search+url.hash);}}>
              <span className="apw-plugin-icon">{categoryIcon(group.pluginId)}</span>
              <span className="apw-plugin-row-copy"><strong>{displayName(group.pluginId)}</strong><small>{category(group.pluginId)} · v{group.active?.version||group.instance?.version||'—'}</small></span>
              <span title={stateText(group)} aria-label={stateText(group)} className={'apw-state-dot '+stateOf(group)}/>
            </button>)}
            {!visibleGroups.length?<HudStateView compact variant={busy==='load'?'loading':'empty'} code={busy==='load'?'SYS // SYNCING':'NO_PLUGINS'} title={busy==='load'?'正在读取插件…':groups.length?'没有匹配的插件':'暂无已安装插件'}/>:null}
          </div>
        </aside>
        <main className="apw-detail hud-panel">
          {selected?<div key={selected.pluginId} className="aih-panel-enter">
            <div className="apw-detail-header">
              <div className="apw-detail-identity"><span className="apw-plugin-icon large">{categoryIcon(selected.pluginId)}</span>
                <div><h3>{displayName(selected.pluginId)}</h3><div className="apw-meta">{category(selected.pluginId)} <span>·</span> v{plugin?.version||instance?.version||'—'} <span>·</span> <span className={'apw-status '+stateOf(selected)}>{stateText(selected)}</span></div></div>
              </div>
              <Space wrap size={8}>
                <Button className="apw-switch-plugin" disableDebounce aria-expanded={libraryOpen} aria-controls="apw-plugin-library" onClick={()=>setLibraryOpen(current=>!current)}>{libraryOpen?'收起列表':'切换插件'}</Button>
                {!enabled&&plugin?<Button key="enable" type="primary" icon={<PlayCircleOutlined/>} disabled={Boolean(busy)} onClick={()=>confirmEnable(plugin,instance)}>启用插件</Button>:null}
              </Space>
            </div>
            <Tabs activeKey={detailTab} onChange={setDetailTab} animated={{ inkBar: true, tabPane: true }} className="apw-detail-tabs" items={[
              {key:'features',label:'功能',children:<div className="apw-content">
                {!enabled?<div className="apw-empty"><AppstoreOutlined/><h4>启用后使用插件功能</h4><p>启用时会显示插件的权限声明，确认后才会加载。</p></div>:<PluginBusinessFeatures
                  key={selected.pluginId}
                  pluginId={selected.pluginId}
                  pluginName={displayName(selected.pluginId)}
                  target={boundTarget}
                  targetName={server.displayName}
                  instanceId={instance?.instanceId}
                  digest={plugin?.digest}
                  viewActive={detailTab === 'features'}
                  generation={doctor?.runtime?.activeGeneration}
                  contributions={selectedContributions}
                  issues={selectedIssues}
                  runtimeDegraded={doctor?.runtime?.state === 'degraded'}
                  activity={<>{activityError?<InlineNote tone="error">{activityError}</InlineNote>:null}<PluginAccountActions key={selected.pluginId} target={boundTarget} pluginId={selected.pluginId} actions={activeActions} loading={activityLoading} onRefresh={()=>void loadActivities()}/></>}
                  onDiagnostics={()=>setDetailTab('diagnostics')}
                />}
              </div>},
              {key:'settings',label:'管理与权限',children:<div className="apw-content">
                <h4>基本信息</h4>
                {enabled&&instance?<p><Button icon={<PauseCircleOutlined/>} disabled={Boolean(busy)} onClick={() => void confirmDisable(instance)}>停用插件</Button></p>:null}
                <dl className="apw-definition"><dt>插件标识</dt><dd className="apw-code">{selected.pluginId}</dd><dt>当前版本</dt><dd>{plugin?.version||'—'}</dd><dt>发布者签名</dt><dd>{signatureLabel(plugin)}</dd><dt>授权状态</dt><dd>{instance?.permissionsAcceptedAt?'已确认权限':'尚无授权记录'}</dd></dl>
                <h4>权限声明</h4>
                <p className="apw-muted">以下权限来自已安装制品；未展示任何凭据值。</p>
                {(proxyBridgePermissionLines(selectedPermissions?.proxyBridge) ?? ['代理桥接权限格式无法核对，请重新探测。']).map(line => <p className="apw-muted" key={line}>{line}</p>)}
                {selectedPermissions?.accountRequest===true?<div className="apw-permission"><SafetyCertificateOutlined/> 受控账号认证请求</div>:null}
                {Array.isArray(selectedPermissions?.network) && selectedPermissions.network.length?<div className="apw-permission-list"><strong>允许访问的服务</strong>{selectedPermissions.network.map((origin:string)=><div className="apw-code" key={origin}>{origin}</div>)}</div>:null}
                {selectedPermissions ? <details className="apw-permission-details"><summary>查看完整权限声明</summary><pre className="apw-codeblock">{JSON.stringify(selectedPermissions,null,2)}</pre></details>:<p className="apw-muted">无可用权限声明。</p>}
                <h4>已安装版本</h4>
                <div className="apw-versions">{selected.versions.map(item=><div key={item.version} className="apw-version-row"><span>v{item.version} {item.version===plugin?.version?'· 当前版本':''}</span><span>{signatureLabel(item)}</span><Space wrap>{item.version!==plugin?.version?<Button size="small" disabled={Boolean(busy)} onClick={()=>confirmEnable(item,instance)}>切换版本</Button>:null}{(!enabled||item.version!==instance?.version)?<Button size="small" danger disabled={Boolean(busy)} onClick={()=>confirmRemove(item)}>卸载</Button>:null}</Space></div>)}</div>
              </div>},
              {key:'diagnostics',label:'运行诊断',children:<div className="apw-content">
                <h4>插件运行情况</h4>
                <p className="apw-muted">{selectedIssues.length+selectedWarnings.length? '检测到 '+(selectedIssues.length+selectedWarnings.length)+' 项需检查的问题。':'当前未发现该插件的诊断问题。'}</p>
                {selectedIssues.map((item,i)=><InlineNote tone="error" key={'err-'+i}>{item.code}{item.detail?' · '+item.detail:''}</InlineNote>)}
                {selectedWarnings.map((item,i)=><InlineNote tone="warning" key={'warn-'+i}>{item.code}{item.detail?' · '+item.detail:''}</InlineNote>)}
                <h4>能力与调用记录</h4>
                {selectedContributions.map(item=><div className="apw-diagnostic-row" key={item.contributionId+':'+item.active}><span className={'apw-status '+(item.active?'running':'inactive')}>{item.active?'活跃':'未激活'}</span><div><strong>{item.capability}</strong><small className="apw-code">{item.contributionId}</small><small>调用 {item.calls||0} · 失败 {item.failures||0} · 拒绝 {item.rejections||0}{item.lastDurationMs?' · 最近 '+item.lastDurationMs+'ms':''}</small>{item.lastError?<small className="apw-attention">{item.lastError}</small>:null}</div></div>)}
                {directContributions(selected.pluginId).length?<Button icon={<ApiOutlined/>} onClick={()=>openInvoke(selected.pluginId)}>开发者调试</Button>:null}
              </div>}
            ]}/>
          </div>:<HudStateView variant={busy==='load'?'loading':'empty'} code={busy==='load'?'SYS // SYNCING':'SELECT_PLUGIN'} title={busy==='load'?'正在加载插件':'选择一个插件'} description={groups.length?'在左侧选择插件，查看其功能和设置。':'安装插件后，功能将在此处展示。'}/>}
        </main>
      </div>
      </>
      )}
      <Drawer title="宿主运行诊断" width="min(680px, 100vw)" open={diagnosticsOpen} onClose={()=>setDiagnosticsOpen(false)} destroyOnClose>
        <p>已发现 {contributionCatalog.length} 项能力，其中 {contributionCatalog.filter(c=>c.active).length} 项活跃。</p>
        {(doctor?.issues||[]).map((item,i)=>{
          const targetId = item.pluginId;
          const body = <>
            <CloseCircleOutlined className="apw-diag-icon-err" />
            <div>
              <div className="apw-diagnostic-head">
                <strong>{targetId?displayName(targetId):'宿主'}</strong>
                <Tag color="error">问题</Tag>
              </div>
              <small className="apw-code">{item.code}</small>
              <small>{item.detail}</small>
            </div>
          </>;
          return targetId ? (
            <button type="button" className="apw-diagnostic-row apw-diagnostic-row--link" key={'issue-'+i} onClick={()=>selectPluginDiagnostics(targetId)}>
              {body}
            </button>
          ) : (
            <div className="apw-diagnostic-row" key={'issue-'+i}>{body}</div>
          );
        })}
        {(doctor?.warnings||[]).map((item,i)=>{
          const targetId = item.pluginId;
          const body = <>
            <WarningOutlined className="apw-diag-icon-warn" />
            <div>
              <div className="apw-diagnostic-head">
                <strong>{targetId?displayName(targetId):'宿主'}</strong>
                <Tag color="warning">提示</Tag>
              </div>
              <small className="apw-code">{item.code}</small>
              <small>{item.detail}</small>
            </div>
          </>;
          return targetId ? (
            <button type="button" className="apw-diagnostic-row apw-diagnostic-row--link" key={'warn-'+i} onClick={()=>selectPluginDiagnostics(targetId)}>
              {body}
            </button>
          ) : (
            <div className="apw-diagnostic-row" key={'warn-'+i}>{body}</div>
          );
        })}
        {!issueCount?<HudStateView compact code="DOCTOR // CLEAN" title="暂无诊断问题"/>:null}
      </Drawer>
      <Modal title="开发者调试" open={Boolean(invokePluginId)} width={760} onCancel={()=>setInvokePluginId('')} footer={[<Button key="close" onClick={()=>setInvokePluginId('')}>关闭</Button>,<Button key="run" type="primary" loading={invokeBusy} disabled={!invokeContributionId} onClick={()=>void runInvoke()}>调用</Button>]}>
        <Space direction="vertical" style={{width:'100%'}}><Select style={{width:'100%'}} value={invokeContributionId||undefined} options={directContributions(invokePluginId).map(item=>({value:item.contributionId,label:item.contributionId}))} onChange={setInvokeContributionId}/><Input.TextArea rows={7} value={invokeValue} onChange={event=>setInvokeValue(event.target.value)} spellCheck={false}/>{invokeResult?<pre className="apw-codeblock">{invokeResult}</pre>:null}</Space>
      </Modal>
      <AihPluginInstallModal target={target} open={installOpen} onClose={()=>setInstallOpen(false)} onInstalled={()=>void load()}/>
    </section>
  );
}

import { useEffect, useMemo, useState } from 'react';
import { Checkbox, Drawer, Form, Input, Modal, Progress, Space, Tag, Typography } from 'antd';
import { ClockCircleOutlined, PlayCircleOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import HudStateView from '@/components/hud/HudStateView';
import Button from '@/components/ui/AppButton';
import { scheduledTasksAPI } from '@/services/scheduled-tasks';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import {
  AccountIdentityCell,
  formatAccountOptionLabel,
  resolveAccountIdentityParts
} from '@/features/accounts/AccountIdentityCell';
import { ActivityParamFields } from '@/features/accounts/ActivityParamFields';
import { getAccountPrimaryLabel, getAccountSecondaryLabel } from '@/features/accounts/AccountBadges';
import { getProviderMenuLabel } from '@/providers/catalog';
import ScheduledTasks from '@/pages/ScheduledTasks';
import type { Account, AccountActivityAction, AccountActivityJob, ActivityParamField, ScheduledTaskEvent, ScheduledTask } from '@/types';

export interface PluginAction {
  provider: string;
  action: AccountActivityAction;
  accounts: Account[];
  event?: ScheduledTaskEvent;
  tasks?: ScheduledTask[];
}

export function collectPluginActions(pluginId: string, accounts: Account[], events: ScheduledTaskEvent[], tasks: ScheduledTask[] = []): PluginAction[] {
  const found = new Map<string, PluginAction>();
  for (const account of accounts) {
    for (const action of account.activityActions || []) {
      if (action.pluginId !== pluginId) continue;
      const key = account.provider + ':' + action.id;
      const current = found.get(key) || { provider: account.provider, action, accounts: [] };
      current.accounts.push(account);
      found.set(key, current);
    }
  }
  for (const event of events) {
    if (event.pluginId !== pluginId || event.kind !== 'activity' || event.available === false || !event.provider || !event.actionId) continue;
    const key = event.provider + ':' + event.actionId;
    const current = found.get(key) || { provider: event.provider, action: { id: event.actionId, label: event.label, description: event.description, pluginId }, accounts: [] };
    current.event = event;
    current.tasks = tasks.filter(task=>task.eventId===event.id);
    found.set(key, current);
  }
  return Array.from(found.values()).sort((a,b) => Number(Boolean(b.action.readOnly))-Number(Boolean(a.action.readOnly)) || a.action.label.localeCompare(b.action.label));
}

const resultLabels: Record<string,string> = {
  completed:'完成', claimed:'领取成功', already_claimed:'今日已领取', nothing_claimable:'暂无可领',
  skipped:'已跳过', error:'失败', not_applicable:'不适用', dry_run:'预览'
};
const terminal = (job: AccountActivityJob | null) => Boolean(job && ['succeeded','partial','failed'].includes(job.status));
function errorText(error: unknown) {
  const e = error as { response?: { data?: { message?: string; error?: string } }; message?: string };
  return e?.response?.data?.message || e?.response?.data?.error || e?.message || '请求失败';
}

function ExecuteActivity({item,onClose,target}:{item:PluginAction;onClose:()=>void;target:WebUiTransportTarget}) {
  const api = useMemo(() => scheduledTasksAPI(target), [target]);
  const [selected,setSelected] = useState<string[]>([]);
  const [search,setSearch] = useState('');
  const [maxAccounts,setMaxAccounts] = useState<number>(Infinity);
  const [fields,setFields] = useState<ActivityParamField[]>([]);
  const [params,setParams] = useState<Record<string,unknown>>({});
  const [ready,setReady] = useState(false);
  const [starting,setStarting] = useState(false);
  const [job,setJob] = useState<AccountActivityJob|null>(null);
  const [error,setError] = useState('');
  const running = starting || Boolean(job && !terminal(job));
  const accountByRef = useMemo(() => new Map(item.accounts.map((account) => [account.accountRef, account])), [item.accounts]);
  const options = useMemo(() => item.accounts.map((account) => {
    const label = getAccountPrimaryLabel(account);
    const secondary = getAccountSecondaryLabel(account);
    const hint = resolveAccountIdentityParts(account.accountRef, account, item.provider).accountHint;
    const optionText = formatAccountOptionLabel(account);
    return {
      value: account.accountRef,
      account,
      label,
      secondary,
      hint,
      searchText: [optionText, label, secondary, account.accountRef].join(' ').toLowerCase()
    };
  }), [item.accounts, item.provider]);
  const visibleOptions = options.filter((option) => option.searchText.includes(search.trim().toLowerCase()));
  const requiredMissing=fields.some(field=>field.required && field.type!=='boolean' && (params[field.key]===undefined || params[field.key]===null || params[field.key]===''));
  const close=()=>{if(!running)onClose();};
  const toggleVisible=(checked:boolean)=>{
    const refs=visibleOptions.map(option=>option.value);
    setSelected(previous=>checked?Array.from(new Set([...previous,...refs])).slice(0,maxAccounts):previous.filter(ref=>!refs.includes(ref)));
  };
  useEffect(()=>{
    let cancelled=false;
    api.params(item.provider,item.action.id).then(result=>{
      if(cancelled)return;
      const schema=result.params || [];
      const limit=schema.find(field=>field.type==='account-refs')?.maxItems;
      if(limit && limit>0){setMaxAccounts(limit);setSelected(previous=>previous.slice(0,limit));}
      setFields(schema.filter(field=>field.type!=='account-refs'));
      setParams(Object.fromEntries(schema.filter(field=>field.type==='boolean'&&field.required).map(field=>[field.key,false])));
      setReady(true);
    }).catch(e=>{if(!cancelled)setError(errorText(e));});
    return ()=>{cancelled=true};
  },[api,item.provider,item.action.id]);
  useEffect(()=>{
    if(!job?.id || terminal(job))return;
    let cancelled=false; let timer:ReturnType<typeof setTimeout>;
    const poll=async()=>{
      try{
        const result=await api.progress(job.id);
        if(cancelled)return;
        if(!result.job || result.job.id !== job.id)throw Error('执行任务不可用');
        setJob(result.job);setError('');
        if(!terminal(result.job))timer=setTimeout(poll,1000);
      }catch(e){if(!cancelled){setError('进度读取失败：'+errorText(e)+'；将继续查询。');timer=setTimeout(poll,3000);}}
    };
    timer=setTimeout(poll,800);
    return ()=>{cancelled=true;clearTimeout(timer)};
  },[api,job?.id,job?.status]);
  const run=async()=>{
    if(!selected.length||!ready||running||requiredMissing)return;
    setStarting(true);setError('');setJob(null);
    try{
      const response=await api.start(item.provider,item.action.id,{...params,accountRefs:[...selected]});
      if(!response.job?.id)throw Error('服务端未返回任务');
      setJob(response.job);
    }catch(e){setError(errorText(e));}finally{setStarting(false);}
  };
  return <Modal title={getProviderMenuLabel(item.provider)+' · '+item.action.label}
    open width="min(840px, calc(100vw - 24px))" onCancel={close} maskClosable={!running} keyboard={!running} closable={!running}
    footer={<Space><Button disabled={running} onClick={close}>关闭</Button>
      <Button type="primary" disabled={!ready||!selected.length||running||requiredMissing} loading={starting}
        onClick={()=>void run()}>{item.action.readOnly?'查询所选账号':'执行'+item.action.label}（{selected.length}）</Button></Space>}>
    <Space direction="vertical" size={14} style={{width:'100%'}}>
      <Typography.Text type="secondary">{item.action.description || '选择要执行此动作的账号。'} {item.action.readOnly?'仅只读查询，不会修改账号状态。':''}</Typography.Text>
      <div className="apw-execution-picker">
        <div className="apw-picker-title"><strong>执行账号</strong><span>已选 {selected.length} / {options.length}{Number.isFinite(maxAccounts)&&maxAccounts<options.length?' · 上限 '+maxAccounts:''}</span></div>
        <Input prefix={<SearchOutlined/>} placeholder="搜索账号" aria-label="搜索执行账号" value={search} onChange={e=>setSearch(e.target.value)} allowClear disabled={running}/>
        <div className="apw-picker-toolbar">
          <Checkbox checked={visibleOptions.length>0&&visibleOptions.every(o=>selected.includes(o.value))}
            indeterminate={visibleOptions.some(o=>selected.includes(o.value))&&!visibleOptions.every(o=>selected.includes(o.value))}
            disabled={running||!ready||!visibleOptions.length}
            onChange={e=>toggleVisible(e.target.checked)}>全选{search.trim()?'搜索结果':''}</Checkbox>
          <Button type="link" size="small" disabled={running||!selected.length} onClick={()=>setSelected([])}>清空选择</Button>
        </div>
        <div className="apw-account-list">
          {visibleOptions.map(option=><label key={option.value} className={'apw-account-row'+(selected.includes(option.value)?' is-selected':'')}>
            <Checkbox aria-label={option.label} checked={selected.includes(option.value)} disabled={running||!ready||(!selected.includes(option.value)&&selected.length>=maxAccounts)}
              onChange={e=>setSelected(previous=>e.target.checked?[...previous,option.value]:previous.filter(ref=>ref!==option.value))}/>
            <div>
              <AccountIdentityCell accountRef={option.value} account={option.account} fallbackProvider={item.provider} layout="inline" interactive={false} />
              {option.secondary && option.secondary !== option.label && option.secondary !== option.hint ? <small>{option.secondary}</small> : null}
            </div>
          </label>)}
          {!visibleOptions.length?<HudStateView compact code="ACCOUNTS // EMPTY" title="没有匹配的账号"/>:null}
        </div>
        {!selected.length?<div className="apw-picker-hint">请先选择账号；空选不会执行。</div>:null}
      </div>
      {fields.length>0?<Form layout="vertical" disabled={running}><ActivityParamFields fields={fields} value={params} onChange={setParams}/></Form>:null}
      {error?<Typography.Text type="danger">{error}</Typography.Text>:null}
      {job?<div className="apw-result-panel">
        <Space wrap style={{marginBottom:8}}><strong>执行结果</strong><Tag color={terminal(job)?'default':'processing'}>{terminal(job)?'已结束':'执行中'}</Tag><span>{job.progress?.completed||0} / {job.progress?.total||selected.length}</span></Space>
        <Progress percent={job.progress?.percent||0} status={job.status==='failed'?'exception':undefined}/>
        {job.summary?<div className="apw-result-summary">
          {(item.action.readOnly?[['完成',job.summary.completed||0],['失败',job.summary.failed||0]]:[['完成',job.summary.completed||0],['领取',job.summary.claimed||0],['已领取',job.summary.alreadyClaimed||0],['失败',job.summary.failed||0]]).map(([label,count])=><div key={label}><span>{label}</span><strong>{count}</strong></div>)}
        </div>:null}
        {job.errorSummary?<Typography.Text type="danger">{job.errorSummary}</Typography.Text>:null}
        <div className="apw-result-list">
          {(job.results||[]).map(result=>{
            const meta=result.metadata || (result as typeof result & {activity?:Record<string,unknown>}).activity || {};
            const facts=[
              result.status==='completed' && typeof meta.todayCheckedIn==='boolean'?(meta.todayCheckedIn?'今日已签到':'今日未签到'):'',
              typeof meta.dailyCredit==='number'?'每日积分 '+meta.dailyCredit:'',
              typeof meta.streakDays==='number'?'连续 '+meta.streakDays+' 天':'',
              typeof meta.totalCredits==='number'?'累计 '+meta.totalCredits+' 积分':'',
              typeof meta.hasBuddy==='boolean'?(meta.hasBuddy?'已有猫猫':'还没有猫猫'):'',
              typeof result.credits==='number'&&result.credits>0?'本次 +'+result.credits:''
            ].filter(Boolean);
            return <div key={result.accountRef} className="apw-result-row">
              <Space wrap>
                <AccountIdentityCell accountRef={result.accountRef} account={accountByRef.get(result.accountRef)} fallbackProvider={item.provider} layout="inline" />
                <Tag color={result.status==='error'?'error':result.status==='claimed'||result.status==='completed'?'success':'default'}>{resultLabels[result.status]||result.status}</Tag>
              </Space>
              <div><Typography.Text type="secondary">{[result.message,result.error,...facts].filter(Boolean).join(' · ')||'—'}</Typography.Text></div>
            </div>;
          })}
        </div>
      </div>:null}
    </Space>
  </Modal>;
}

export default function PluginAccountActions({target,pluginId,actions,loading,onRefresh}:{target:WebUiTransportTarget;pluginId:string;actions:PluginAction[];loading:boolean;onRefresh:()=>void}) {
  const [execute,setExecute]=useState<PluginAction|null>(null);
  const [schedule,setSchedule]=useState<PluginAction|null>(null);
  const scheduleInfo=(item:PluginAction)=>{
    if(!item.event)return '不支持定时执行';
    const tasks=item.tasks||[];
    const enabled=tasks.filter(task=>task.enabled);
    if(!tasks.length)return '尚未配置定时任务';
    const next=enabled.map(task=>task.nextRunAt).filter(value=>value>Date.now()).sort((a,b)=>a-b)[0];
    return tasks.length+' 项任务 · '+enabled.length+' 项启用'+(next?' · 下次 '+new Intl.DateTimeFormat('zh-CN', {month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}).format(next).replace(/\//g,'-'):'');
  };
  return <>
    <div>
      <div className="apw-action-heading"><div><h4>可用功能</h4><span className="apw-muted">选择账号执行操作，或创建定时任务。</span></div><Button size="small" icon={<ReloadOutlined/>} loading={loading} onClick={onRefresh}>刷新账号</Button></div>
      {!actions.length?<HudStateView compact code="ACTIONS // EMPTY" title={loading?'正在读取可用功能…':'未发现此插件可执行的账号或定时事件'}/>:null}
      <div className="apw-action-grid">
        {actions.map(item=><div key={item.provider+':'+item.action.id} className="apw-action-card">
          <div className="apw-action-title"><span className="apw-plugin-icon">{item.action.readOnly?<SearchOutlined/>:<PlayCircleOutlined/>}</span><div><strong>{item.action.label}</strong>{item.action.readOnly?<div className="apw-muted">只读查询</div>:null}</div></div>
          <p className="apw-action-desc">{item.action.description||item.event?.description||'对所选账号执行此操作'}</p>
          <div className="apw-action-schedule"><ClockCircleOutlined/> <span>{scheduleInfo(item)}</span></div>
          <div className="apw-action-foot"><span className="apw-action-count">{getProviderMenuLabel(item.provider)} · {item.accounts.length} 个账号</span><Space wrap size={8}>
            <Button type="primary" size="small" icon={item.action.readOnly?<SearchOutlined/>:<PlayCircleOutlined/>} disabled={!item.accounts.length||loading} onClick={()=>setExecute(item)}>{item.action.readOnly?'查询状态':'立即'+item.action.label}</Button>
            {item.event?<Button size="small" icon={<ClockCircleOutlined/>} onClick={()=>setSchedule(item)}>设置定时{item.action.readOnly?'查询':item.action.label}</Button>:null}
          </Space></div>
        </div>)}
      </div>
    </div>
    {execute?<ExecuteActivity target={target} key={execute.provider+':'+execute.action.id} item={execute} onClose={()=>setExecute(null)}/>:null}
    <Drawer title={schedule?getProviderMenuLabel(schedule.provider)+' · 定时'+schedule.action.label:'定时设置'} open={Boolean(schedule)} width="min(1060px, 100vw)" onClose={()=>{setSchedule(null);onRefresh();}} destroyOnClose>
      {schedule?.event?<ScheduledTasks key={schedule.event.id} scopePluginId={pluginId} scopeEventId={schedule.event.id} autoCreate />:null}
    </Drawer>
  </>;
}

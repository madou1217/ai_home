import { useEffect, useMemo, useState } from 'react';
import { Checkbox, Drawer, Empty, Form, Modal, Progress, Select, Space, Tag, Typography } from 'antd';
import { ClockCircleOutlined, PlayCircleOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { accountsAPI } from '@/services/api';
import { ActivityParamFields } from '@/features/accounts/ActivityParamFields';
import { getAccountPrimaryLabel } from '@/features/accounts/AccountBadges';
import ScheduledTasks from '@/pages/ScheduledTasks';
import type { Account, AccountActivityAction, AccountActivityJob, ActivityParamField, ScheduledTaskEvent } from '@/types';

export interface PluginAction {
  provider: string;
  action: AccountActivityAction;
  accounts: Account[];
  event?: ScheduledTaskEvent;
}

export function collectPluginActions(pluginId: string, accounts: Account[], events: ScheduledTaskEvent[]): PluginAction[] {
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

function ExecuteActivity({item,onClose}:{item:PluginAction;onClose:()=>void}) {
  const [selected,setSelected] = useState<string[]>([]);
  const [fields,setFields] = useState<ActivityParamField[]>([]);
  const [params,setParams] = useState<Record<string,unknown>>({});
  const [ready,setReady] = useState(false);
  const [starting,setStarting] = useState(false);
  const [job,setJob] = useState<AccountActivityJob|null>(null);
  const [error,setError] = useState('');
  const running = starting || Boolean(job && !terminal(job));
  const options = useMemo(()=>item.accounts.map(account=>({value:account.accountRef,label:getAccountPrimaryLabel(account)})),[item.accounts]);
  useEffect(()=>{
    let cancelled=false;
    accountsAPI.listActivityParamOptions({provider:item.provider,actionId:item.action.id}).then(result=>{
      if(cancelled)return;
      if(!result.ok){setError(result.error || '读取动作参数失败');return;}
      setFields((result.params || []).filter(field=>field.type!=='account-refs'));
      setReady(true);
    }).catch(e=>{if(!cancelled)setError(errorText(e));});
    return ()=>{cancelled=true};
  },[item.provider,item.action.id]);
  useEffect(()=>{
    if(!job?.id || terminal(job))return;
    let cancelled=false; let timer:ReturnType<typeof setTimeout>;
    const poll=async()=>{
      try{
        const result=await accountsAPI.getAccountActivityJob(job.id);
        if(cancelled)return;
        if(!result.ok || !result.job)throw Error('执行任务不可用');
        setJob(result.job);
        if(!terminal(result.job))timer=setTimeout(poll,1000);
      }catch(e){if(!cancelled){setError('进度读取失败：'+errorText(e)+'；将继续查询。');timer=setTimeout(poll,3000);}}
    };
    timer=setTimeout(poll,800);
    return ()=>{cancelled=true;clearTimeout(timer)};
  },[job?.id,job?.status]);
  const run=async()=>{
    if(!selected.length||!ready||running)return;
    setStarting(true);setError('');setJob(null);
    try{
      const response=await accountsAPI.startAccountActivityJob({providers:[item.provider],actionId:item.action.id,params:{...params,accountRefs:[...selected]}});
      if(!response.ok||!response.job)throw Error('服务端未返回任务');
      setJob(response.job);
    }catch(e){setError(errorText(e));}finally{setStarting(false);}
  };
  return <Modal title={item.provider.toUpperCase()+' · '+item.action.label}
    open width={740} onCancel={onClose} maskClosable={!running} closable={!starting}
    footer={<Space><Button onClick={onClose}>{running?'关闭面板（任务继续）':'关闭'}</Button>
      <Button type="primary" disabled={!ready||!selected.length||running} loading={starting}
        onClick={()=>void run()}>{item.action.readOnly?'查询所选账号':'执行'+item.action.label}（{selected.length}）</Button></Space>}>
    <Space direction="vertical" size={14} style={{width:'100%'}}>
      <Typography.Text type="secondary">{item.action.description || '选择要执行此动作的账号。'} {item.action.readOnly?'仅查询，不会领取积分。':''}</Typography.Text>
      <div>
        <Space style={{marginBottom:8}} wrap><strong>执行账号</strong><Tag>{selected.length} / {options.length}</Tag>
          <Checkbox checked={options.length>0&&selected.length===options.length}
            indeterminate={selected.length>0&&selected.length<options.length}
            disabled={running||!options.length}
            onChange={e=>setSelected(e.target.checked?options.map(o=>o.value):[])}>全选</Checkbox></Space>
        <Select mode="multiple" showSearch optionFilterProp="label" allowClear disabled={running}
          style={{width:'100%'}} placeholder="请选择账号（不选不会执行）" options={options} value={selected} onChange={setSelected} />
      </div>
      {fields.length>0?<Form layout="vertical" disabled={running}><ActivityParamFields fields={fields} value={params} onChange={setParams}/></Form>:null}
      {error?<Typography.Text type="danger">{error}</Typography.Text>:null}
      {job?<div>
        <Space wrap style={{marginBottom:8}}><strong>执行结果</strong><Tag color={terminal(job)?'default':'processing'}>{terminal(job)?'已结束':'执行中'}</Tag><span>{job.progress?.completed||0} / {job.progress?.total||selected.length}</span></Space>
        <Progress percent={job.progress?.percent||0} status={job.status==='failed'?'exception':undefined}/>
        {job.summary?<Typography.Text type="secondary">完成 {job.summary.completed||0} · 领取 {job.summary.claimed||0} · 已领取 {job.summary.alreadyClaimed||0} · 失败 {job.summary.failed||0}</Typography.Text>:null}
        <div style={{maxHeight:360,overflowY:'auto'}}>
          {(job.results||[]).map(result=>{
            const meta=result.metadata || (result as typeof result & {activity?:Record<string,unknown>}).activity || {};
            const facts=[
              result.status==='completed' && typeof meta.todayCheckedIn==='boolean'?(meta.todayCheckedIn?'今日已签到':'今日未签到'):'',
              typeof meta.dailyCredit==='number'?'每日积分 '+meta.dailyCredit:'',
              typeof meta.streakDays==='number'?'连续 '+meta.streakDays+' 天':'',
              typeof meta.totalCredits==='number'?'累计 '+meta.totalCredits+' 积分':'',
              typeof result.credits==='number'&&result.credits>0?'本次 +'+result.credits:''
            ].filter(Boolean);
            return <div key={result.accountRef} style={{padding:'10px 0',borderBottom:'1px solid var(--ant-color-border-secondary, #8883)'}}>
              <Space wrap><strong>{options.find(o=>o.value===result.accountRef)?.label || result.displayName || result.accountRef}</strong><Tag color={result.status==='error'?'error':result.status==='claimed'||result.status==='completed'?'success':'default'}>{resultLabels[result.status]||result.status}</Tag></Space>
              <div><Typography.Text type="secondary">{[result.message,result.error,...facts].filter(Boolean).join(' · ')||'—'}</Typography.Text></div>
            </div>;
          })}
        </div>
      </div>:null}
    </Space>
  </Modal>;
}

export default function PluginAccountActions({pluginId,actions,loading,onRefresh}:{pluginId:string;actions:PluginAction[];loading:boolean;onRefresh:()=>void}) {
  const [execute,setExecute]=useState<PluginAction|null>(null);
  const [schedule,setSchedule]=useState<PluginAction|null>(null);
  return <>
    <div style={{width:'100%',borderTop:'1px solid var(--ant-color-border-secondary, #8883)',paddingTop:10}}>
      <Space style={{display:'flex',justifyContent:'space-between',marginBottom:8}} wrap>
        <strong>可用操作</strong>
        <Button size="small" icon={<ReloadOutlined/>} loading={loading} onClick={onRefresh}>刷新账号</Button>
      </Space>
      {!actions.length?<Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={loading?'正在读取可用操作…':'未发现此插件可执行的账号或定时事件'} />:null}
      {actions.map(item=><div key={item.provider+':'+item.action.id} style={{padding:'12px 0',borderTop:'1px solid var(--ant-color-border-secondary, #8883)',display:'flex',flexWrap:'wrap',alignItems:'center',justifyContent:'space-between',gap:12}}>
        <div style={{flex:'1 1 230px',minWidth:0}}>
          <Space wrap><strong>{item.action.label}</strong><Tag>{item.provider.toUpperCase()}</Tag><Tag>{item.accounts.length} 个账号</Tag>{item.action.readOnly?<Tag>只读</Tag>:null}</Space>
          <div><Typography.Text type="secondary">{item.action.description||item.event?.description||'对所选账号执行此操作'}</Typography.Text></div>
        </div>
        <Space wrap>
          <Button type="primary" size="small" icon={<PlayCircleOutlined/>} disabled={!item.accounts.length||loading} onClick={()=>setExecute(item)}>{item.action.readOnly?'查询状态':'立即'+item.action.label}</Button>
          {item.event?<Button size="small" icon={<ClockCircleOutlined/>} onClick={()=>setSchedule(item)}>设置定时{item.action.readOnly?'查询':item.action.label}</Button>:null}
        </Space>
      </div>)}
    </div>
    {execute?<ExecuteActivity key={execute.provider+':'+execute.action.id} item={execute} onClose={()=>setExecute(null)}/>:null}
    <Drawer title={schedule?schedule.provider.toUpperCase()+' · 定时'+schedule.action.label:'定时设置'} open={Boolean(schedule)} width="min(1060px, 100vw)" onClose={()=>setSchedule(null)} destroyOnClose>
      {schedule?.event?<ScheduledTasks key={schedule.event.id} scopePluginId={pluginId} scopeEventId={schedule.event.id} autoCreate />:null}
    </Drawer>
  </>;
}

import { useState } from 'react';
import { Space, Switch, Tabs, Tag } from 'antd';
import { ArrowLeftOutlined, DeleteOutlined, EditOutlined, MailOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import HudStateView from '@/components/hud/HudStateView';
import { useActiveServerContext } from '@/services/server-context';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { eventNames, pending, statusNames, type Config } from './mail-api';
import MailComposer from './MailComposer';
import MailEditors, { type Editor } from './MailEditors';
import { useMail } from './use-mail';
import './mail.css';

interface Props { target: WebUiTransportTarget; back: () => void }

export default function MailPanel({ target, back }: Props) {
  const server = useActiveServerContext();
  const mail = useMail(target);
  const { data, saving, reading, refresh, save, confirm, error, setError } = mail;
  const [dialog, setDialog] = useState<{ editor: Editor; config: Config }>();
  const [tab, setTab] = useState('notify');
  const config = data?.config;
  const open = (editor: Editor) => {
    setError('');
    if (config) setDialog({ editor, config });
  };
  const remove = (kind: 'accounts' | 'templates', id: string, name: string) => {
    if (!config) return;
    confirm({ title: `删除${kind === 'accounts' ? '发件账号' : '模板'}「${name}」？`,
      content: kind === 'accounts' ? '同时移除已保存的 SMTP 授权码，不影响模型账号。' : '不会修改已经套用的正文。',
      okText: '删除', cancelText: '取消', okButtonProps: { danger: true },
      onOk: () => save({ ...config, [kind]: config[kind].filter(x => x.id !== id) }) });
  };
  const toggle = (enabled: boolean) => {
    if (!config) return;
    confirm({ title: `${enabled ? '启用' : '停用'}邮箱通知？`, okText: enabled ? '启用' : '停用', cancelText: '取消',
      content: enabled ? `在 ${server.displayName} 允许手动发信。${config.hook.events.length ? `自动通知将发送至 ${config.hook.to}。` : '当前未选自动通知事件。'}`
        : '停止自动和手动发送，取消尚未开始的排队邮件，保留账号与模板。已交给服务器的邮件无法撤回。',
      onOk: () => save({ ...config, enabled }) });
  };
  const hook = config?.hook;
  const active = config?.accounts.find(a => a.id === hook?.accountId);
  const rule = config?.templates.find(t => t.id === hook?.templateId);
  const queued = data?.receipts.filter(pending).length || 0;
  return <section className="mail-panel hud-panel" aria-label="邮箱通知">
    <div className="mail-row">
      <Space wrap>
        <Button icon={<ArrowLeftOutlined />} onClick={back} disabled={saving}>全部插件</Button>
        <h2><MailOutlined /> 邮箱通知</h2><Tag>内置 · SMTP</Tag>
      </Space>
      <Space wrap>
        <Button icon={<ReloadOutlined />} onClick={refresh} loading={reading} disabled={saving}>刷新</Button>
        {config && <Switch aria-label="启用邮箱通知" checkedChildren="已启用" unCheckedChildren="已停用" checked={config.enabled} disabled={saving} onChange={toggle} />}
      </Space>
    </div>
    <p>操作设备：{server.displayName} · {target.remoteEndpoint || target.targetOrigin}</p>
    {error && !dialog && <InlineNote tone="error">{error}</InlineNote>}
    {!config && reading && <HudStateView compact variant="loading" title="正在读取邮箱通知配置…" />}
    {config && hook && data && <>
      {queued > 0 && <InlineNote>有 {queued} 封邮件正在处理，修改邮箱配置会取消尚未开始的发送。</InlineNote>}
      {!!data.dropped && <InlineNote tone="warning">本次服务运行有 {data.dropped} 条通知未入队，请检查模板长度和发件队列。</InlineNote>}
      <Tabs activeKey={tab} onChange={setTab} animated={{ inkBar: true, tabPane: true }} items={[
        { key: 'notify', label: '账号与通知', children: <>
          <div className="mail-row"><h3>发件账号</h3><Button type="primary" icon={<PlusOutlined />} onClick={() => open({ kind: 'account' })} disabled={saving}>添加账号</Button></div>
          {!config.accounts.length && <p>先添加 SMTP 发件账号，再启用插件。发件账号不参与模型路由。</p>}
          {config.accounts.map(a => <div className="mail-row mail-item" key={a.id}>
            <div><strong>{a.name}</strong> · {a.from}<small>{a.host}:{a.port} · {a.security.toUpperCase()} · {a.username ? '已配置认证' : '免登录中继'}</small></div>
            <Space wrap>
              <Button size="small" icon={<EditOutlined />} disabled={saving} onClick={() => open({ kind: 'account', value: a })}>编辑</Button>
              <Button size="small" danger icon={<DeleteOutlined />} disabled={saving} onClick={() => remove('accounts', a.id, a.name)}>删除</Button>
            </Space>
          </div>)}
          <div className="mail-row mail-rule">
            <h3>自动通知{!config.enabled ? ' · 已暂停' : ''}</h3>
            <Button icon={<EditOutlined />} onClick={() => open({ kind: 'hook' })} disabled={saving}>通知规则</Button>
          </div>
          {hook.events.length ? <div className="mail-item">
            {hook.events.map(event => <Tag key={event}>{eventNames[event]}</Tag>)}
            <small>{active?.from} → {hook.to} · {rule?.name || '默认模板'}</small>
          </div> : <p>未订阅事件。可选回合完成、失败或等待输入。</p>}
          <p>监听本设备的 Chat 和已接入的 Provider Hook。不安装新脚本，不附带对话、命令或路径。</p>
        </> },
        { key: 'send', label: '写信与模板', children: <MailComposer config={config} mail={mail}
          edit={value => open({ kind: 'template', value })} remove={item => remove('templates', item.id, item.name)} /> },
        { key: 'receipts', label: `发送记录${queued ? ` (${queued})` : ''}`, children: <>
          <p>仅保留本次运行最近 60 条。服务器接收不代表到达收件箱，重启不会补发。刷新可查看新通知。</p>
          {!data.receipts.length && <p>尚无发送记录。</p>}
          {data.receipts.map(row => <div className="mail-row mail-item" key={row.id}>
            <div><strong>{row.event === 'manual' ? '手动发送' : eventNames[row.event]}</strong> · {config.accounts.find(a => a.id === row.accountId)?.name || '已删除账号'}
              <small>{new Date(row.at).toLocaleString()} · {row.id.slice(0, 8)}</small></div>
            <span className={`mail-${row.status}`}>{statusNames[row.status]}{row.detail && <small>{row.detail}</small>}</span>
          </div>)}
        </> }
      ]} />
      {tab === 'send' && data.receipts.length > 0 && <div className="mail-latest" role="status">
        最近一封：{statusNames[data.receipts[0].status]} {data.receipts[0].detail}
        <Button type="link" onClick={() => setTab('receipts')}>查看记录</Button>
      </div>}
      {dialog && <MailEditors {...dialog} saving={saving} error={error} onClose={() => { setDialog(undefined); setError(''); }}
        onSave={async (next, passwords) => { if (await save(next, passwords)) setDialog(undefined); }} />}
    </>}
  </section>;
}

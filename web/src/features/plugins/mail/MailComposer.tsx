import { useRef, useState } from 'react';
import { Dropdown, Input, Select, Space } from 'antd';
import { EditOutlined, EllipsisOutlined, PlusOutlined, SendOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { newId, type Config, type Letter, type Template } from './mail-api';
import type { useMail } from './use-mail';

interface Props {
  config: Config;
  mail: ReturnType<typeof useMail>;
  edit: (item?: Template) => void;
  remove: (item: Template) => void;
}

export default function MailComposer({ config, mail, edit, remove }: Props) {
  const { confirm, saving } = mail;
  const [draft, setDraft] = useState<Letter>({ accountId: '', to: '', subject: '', body: '' });
  const [submitted, setSubmitted] = useState(false);
  const request = useRef('');
  const change = (patch: Partial<Letter>) => {
    request.current = '';
    setSubmitted(false);
    setDraft(prev => ({ ...prev, ...patch }));
  };
  const from = config.accounts.find(a => a.id === draft.accountId);
  const send = () => {
    if (!from || saving || !config.enabled) return;
    confirm({
      title: '确认发送邮件？',
      content: <div className="mail-confirm">{from.from} → {draft.to}<br />{draft.subject}</div>,
      okText: '确认发送', cancelText: '取消',
      onOk: async () => {
        request.current ||= newId();
        const ok = await mail.send({ ...draft, to: draft.to.trim(), subject: draft.subject.trim() }, config.revision, request.current);
        if (ok) setSubmitted(true);
      }
    });
  };
  const apply = (item: Template) => {
    const when = new Date().toLocaleString();
    const render = (text: string) => text.replace(/\{\{event\}\}/g, '手动发送').replace(/\{\{provider\}\}/g, 'AIH').replace(/\{\{time\}\}/g, when);
    const fill = () => change({ subject: render(item.subject), body: render(item.body) });
    if (!draft.subject && !draft.body) fill();
    else confirm({ title: '用模板替换当前主题和正文？', okText: '替换', cancelText: '取消', onOk: fill });
  };
  return <div className="mail-compose">
    <div className="mail-fields">
      <div><label htmlFor="mail-account">发件账号</label>
        <Select id="mail-account" placeholder="选择发件账号" value={from?.id} disabled={saving}
          options={config.accounts.map(a => ({ value: a.id, label: `${a.name} · ${a.from}` }))}
          onChange={accountId => change({ accountId })} /></div>
      <div><label htmlFor="mail-to">收件人</label>
        <Input id="mail-to" value={draft.to} disabled={saving} placeholder="单个收件地址" onChange={e => change({ to: e.target.value })} /></div>
      <div><label htmlFor="mail-subject">主题</label>
        <Input id="mail-subject" value={draft.subject} disabled={saving} onChange={e => change({ subject: e.target.value })} /></div>
      <div><label htmlFor="mail-body">正文</label>
        <Input.TextArea id="mail-body" value={draft.body} rows={7} disabled={saving} onChange={e => change({ body: e.target.value })} /></div>
      {!config.enabled && <InlineNote>插件已停用，启用后可发信。</InlineNote>}
      {submitted && <InlineNote>已提交，请在发送记录核对结果。修改内容后可再次发送。</InlineNote>}
      <Space wrap><Button type="primary" icon={<SendOutlined />} onClick={send} loading={saving}
        disabled={!config.enabled || !from || !draft.to.trim() || !draft.subject.trim() || !draft.body.trim() || submitted}>发送邮件</Button>
        {submitted && <Button onClick={() => change({ to: '', subject: '', body: '' })}>写下一封</Button>}
      </Space>
    </div>
    <div className="mail-templates">
      <div className="mail-row"><strong>邮件模板</strong><Button size="small" icon={<PlusOutlined />} disabled={saving} onClick={() => edit()}>添加模板</Button></div>
      <p>点击套用，右键或点更多管理模板。</p>
      {config.templates.map(item => {
        const menu = {
          items: [
            { key: 'use', label: '套用模板', onClick: () => apply(item) },
            { key: 'edit', label: '编辑模板', icon: <EditOutlined />, onClick: () => edit(item) },
            { key: 'remove', label: '删除模板', danger: true, onClick: () => remove(item) }
          ]
        };
        return <Dropdown key={item.id} trigger={['contextMenu']} menu={menu} disabled={saving}>
          <div className="mail-row mail-template">
            <button type="button" className="mail-apply" onClick={() => apply(item)} disabled={saving}><strong>{item.name}</strong><small>{item.subject}</small></button>
            <Dropdown trigger={['click']} menu={menu} disabled={saving}>
              <Button type="text" aria-label={`管理模板 ${item.name}`} icon={<EllipsisOutlined />} />
            </Dropdown>
          </div>
        </Dropdown>;
      })}
    </div>
  </div>;
}

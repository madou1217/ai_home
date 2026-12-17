import { useState } from 'react';
import { Checkbox, Form, Input, InputNumber, Modal, Select } from 'antd';
import InlineNote from '@/components/ui/InlineNote';
import { eventNames, newId } from './mail-api';
import type { Account, Config, Hook, Template } from './mail-api';

export type Editor = { kind: 'account'; value?: Account } | { kind: 'template'; value?: Template } | { kind: 'hook' };
interface Props {
  editor: Editor;
  config: Config;
  saving: boolean;
  error: string;
  onClose: () => void;
  onSave: (next: Config, passwords?: Record<string, string>) => void;
}

const required = [{ required: true, whitespace: true, message: '请填写此项' }];
const address = { type: 'email' as const, message: '请填写单个邮件地址' };
const templatesHelp = '自动通知可用 {{event}}、{{provider}}、{{time}}。手动套用后可修改。';

function replace<T extends { id: string }>(items: T[], value: T) {
  return items.some(x => x.id === value.id) ? items.map(x => x.id === value.id ? value : x) : [...items, value];
}

export default function MailEditors({ editor, config, saving, error, onClose, onSave }: Props) {
  const [form] = Form.useForm();
  const [id] = useState(newId);
  const title = editor.kind === 'hook' ? '通知规则' : `${editor.value ? '编辑' : '添加'}${editor.kind === 'account' ? '发件账号' : '邮件模板'}`;
  const initial = editor.kind === 'hook' ? config.hook : editor.value || (editor.kind === 'account'
    ? { security: 'starttls', port: 587, username: '' } : {});
  const submit = (values: Account & Template & Hook & { password?: string }) => {
    if (editor.kind === 'hook') {
      onSave({ ...config, hook: { accountId: values.accountId || '', templateId: values.templateId || '', to: values.to?.trim() || '', events: values.events || [] } });
    } else if (editor.kind === 'account') {
      const account = { id: editor.value?.id || id, name: values.name.trim(), host: values.host.trim(),
        from: values.from.trim(), security: values.security, port: values.port, username: values.username?.trim() || '' };
      onSave({ ...config, accounts: replace(config.accounts, account) }, values.password ? { [account.id]: values.password } : undefined);
    } else {
      const template = { id: editor.value?.id || id, name: values.name.trim(), subject: values.subject.trim(), body: values.body };
      onSave({ ...config, templates: replace(config.templates, template) });
    }
  };
  return <Modal title={title} open width={530} onCancel={onClose} okText="保存" cancelText="取消" confirmLoading={saving}
    onOk={() => form.submit()} maskClosable={false} closable={!saving} keyboard={!saving} cancelButtonProps={{ disabled: saving }}>
    <Form layout="vertical" form={form} initialValues={initial} disabled={saving} onFinish={submit} autoComplete="off">
      {editor.kind === 'account' && <>
        <Form.Item name="name" label="账号名称" rules={required}><Input placeholder="例如 团队通知" /></Form.Item>
        <Form.Item name="from" label="发件地址" rules={[...required, address]}><Input placeholder="notice@example.com" /></Form.Item>
        <Form.Item name="host" label="SMTP 主机" rules={required}><Input placeholder="smtp.example.com" /></Form.Item>
        <div className="mail-connection">
          <Form.Item name="security" label="加密方式" rules={[{ required: true }]}>
            <Select onChange={v => form.setFieldValue('port', v === 'tls' ? 465 : 587)} options={[
              { value: 'starttls', label: 'STARTTLS' }, { value: 'tls', label: 'TLS' }
            ]} />
          </Form.Item>
          <Form.Item name="port" label="端口" rules={[{ required: true, message: '填写端口' }]}><InputNumber min={1} max={65535} precision={0} /></Form.Item>
        </div>
        <Form.Item name="username" label="登录名" extra="通常为完整邮箱地址。仅免登录中继可将两项留空。"><Input autoComplete="off" /></Form.Item>
        <Form.Item name="password" label="SMTP 授权码" extra={editor.value?.username ? '不变则留空；连接或身份变化须重新填写。清空登录名会删除授权码。' : '使用加密连接与 AUTH PLAIN 认证。'}>
          <Input.Password autoComplete="new-password" />
        </Form.Item>
      </>}
      {editor.kind === 'template' && <>
        <Form.Item name="name" label="模板名称" rules={required}><Input /></Form.Item>
        <Form.Item name="subject" label="邮件主题" rules={required}><Input /></Form.Item>
        <Form.Item name="body" label="正文" extra={templatesHelp} rules={required}><Input.TextArea rows={6} /></Form.Item>
      </>}
      {editor.kind === 'hook' && <>
        <Form.Item name="events" label="触发时机" extra="不选事件即关闭自动通知。只发送事件信息，不附对话内容。">
          <Checkbox.Group options={Object.entries(eventNames).map(([value, label]) => ({ value, label }))} />
        </Form.Item>
        <Form.Item name="accountId" label="发件账号"><Select allowClear placeholder="选择 SMTP 账号" options={config.accounts.map(a => ({ value: a.id, label: `${a.name} · ${a.from}` }))} /></Form.Item>
        <Form.Item name="to" label="通知收件人" rules={[address]}><Input placeholder="单个收件地址" /></Form.Item>
        <Form.Item name="templateId" label="邮件模板"><Select options={[
          { value: '', label: '默认 · 事件、Provider 与时间' }, ...config.templates.map(t => ({ value: t.id, label: t.name }))
        ]} /></Form.Item>
        <InlineNote>{config.enabled ? '保存后对当前 Server 的 Chat 与已接入的 Provider Hook 生效。' : '插件已停用，保存后仍需启用才能发送。'}</InlineNote>
      </>}
      {error && <InlineNote tone="error">{error}</InlineNote>}
    </Form>
  </Modal>;
}

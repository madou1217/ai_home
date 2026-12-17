import { useCallback, useEffect, useState } from 'react';
import { AutoComplete, Form, InputNumber, Space, Spin } from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import type { Account, AccountConcurrencyLimit, EffectiveConcurrency } from '@/types';
import { clientKeysAPI, concurrencyAPI } from '@/services/api';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingSection, { SettingRow } from '@/components/ui/SettingSection';

type Limit = Omit<AccountConcurrencyLimit, 'accountRef'>;
type Draft = { kind: 'account' | 'model'; saved?: Limit };

const required = [{ required: true, message: '请输入非负整数' }];

export default function AccountConcurrency({ account, models }: { account: Account; models: readonly string[] }) {
  const { target, isCurrent, confirm } = useDeviceOperationScope();
  const [snapshot, setSnapshot] = useState<{ limits: Limit[]; live: EffectiveConcurrency }>();
  const [draft, setDraft] = useState<Draft>();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  const { provider, accountRef } = account;
  const load = useCallback(async () => {
    if (!isCurrent()) return;
    setLoading(true);
    setError('');
    setSnapshot(undefined);
    try {
      const [limits, live] = await Promise.all([
        concurrencyAPI.list({ provider, accountRef }, target),
        clientKeysAPI.effectiveConcurrency({ provider, account: accountRef }, target)
      ]);
      if (isCurrent()) setSnapshot({ limits, live });
    } catch (err) {
      if (isCurrent()) setError(err instanceof Error ? err.message : '读取账号限制失败');
    } finally {
      if (isCurrent()) setLoading(false);
    }
  }, [accountRef, provider, target, isCurrent]);
  useEffect(() => { void load(); }, [load]);

  const write = async (payload: Limit | { modelId: string; delete: true }) => {
    if (!isCurrent() || saving || !snapshot) return;
    setSaving(true);
    setError('');
    setNote('');
    try {
      const applied = await concurrencyAPI.write(account, target, payload);
      if (!isCurrent()) return;
      setDraft(undefined);
      setNote(applied ? '网关已重新加载账号限制。' : '已保存，网关尚未确认生效，请稍后刷新。');
      await load();
    } catch (err) {
      if (isCurrent()) setError(err instanceof Error ? err.message : '保存失败，请刷新后核对');
    } finally {
      if (isCurrent()) setSaving(false);
    }
  };
  const edit = (next?: Draft) => { setDraft(next); setNote(''); setError(''); };
  const remove = (row: Limit) => confirm({
    title: row.modelId ? `移除 ${row.modelId} 的并发上限？` : '移除账号总量覆盖？',
    content: row.modelId ? '账号总量、系统和客户端 Key 仍然生效。' : '恢复供应商或网关默认并发，同时移除该账号的 RPM、TPM 覆盖。',
    okText: '移除', cancelText: '取消', okButtonProps: { danger: true }, onOk: () => write({ modelId: row.modelId, delete: true })
  });
  const submit = (values: Limit) => {
    if (!draft || !snapshot) return;
    const modelId = draft.kind === 'model' ? values.modelId.trim() : '';
    if (!draft.saved && snapshot.limits.some(row => row.modelId === modelId)) {
      setError('此模型已有覆盖，请返回列表编辑。');
      return;
    }
    // Historical model rows may have unused rate fields. Never erase them on a concurrency edit.
    void write({
      modelId, maxConcurrency: values.maxConcurrency,
      rpmLimit: values.rpmLimit ?? draft.saved?.rpmLimit ?? 0,
      tpmLimit: values.tpmLimit ?? draft.saved?.tpmLimit ?? 0
    });
  };
  const total = snapshot?.limits.find(row => !row.modelId);
  const modelLimits = snapshot?.limits.filter(row => row.modelId) ?? [];
  const controls = (kind: Draft['kind'], saved?: Limit) => (
    <Space wrap>
      <Button size="small" icon={<EditOutlined />} disabled={saving} onClick={() => edit({ kind, saved })}>{saved ? '编辑' : '设置账号上限'}</Button>
      {saved && <Button size="small" icon={<DeleteOutlined />} danger disabled={saving} onClick={() => remove(saved)}>移除</Button>}
    </Space>
  );
  return (
    <SettingSection title="账号限流与并发" description="只作用于此账号。模型上限不能放宽账号总量。RPM 和 TPM 分别限制每分钟的请求数和 Tokens。"
      extra={!draft && <Button icon={<ReloadOutlined />} disabled={loading || saving} onClick={() => { setNote(''); void load(); }}>刷新</Button>}>
      {loading && <Spin />}
      {error && <InlineNote tone="error">{error}</InlineNote>}
      {note && <span role="status">{note}</span>}
      {snapshot && (draft ? (
        <Form layout="vertical" initialValues={draft.saved || { modelId: '', rpmLimit: 0, tpmLimit: 0 }} onFinish={submit} disabled={saving}>
          {draft.kind === 'model' && <Form.Item name="modelId" label="模型 ID" rules={[{ required: true, whitespace: true, message: '请指定模型' }]}>
            <AutoComplete disabled={!!draft.saved} options={models.map(value => ({ value }))} placeholder="选择或输入完整模型 ID" />
          </Form.Item>}
          <Space wrap align="start">
            <Form.Item name="maxConcurrency" label="最大并发" rules={required}>
              <InputNumber min={0} max={1024} precision={0} />
            </Form.Item>
            {draft.kind === 'account' && <>
              <Form.Item name="rpmLimit" label="RPM 上限" rules={required}><InputNumber min={0} precision={0} /></Form.Item>
              <Form.Item name="tpmLimit" label="TPM 上限" rules={required}><InputNumber min={0} precision={0} /></Form.Item>
            </>}
          </Space>
          <p>0 表示该层不限{draft.kind === 'account' ? '，不再继承供应商默认并发。移除覆盖可恢复继承。' : '，仍受账号、系统和客户端 Key 约束。'}</p>
          <Space><Button type="primary" htmlType="submit" loading={saving}>保存上限</Button><Button onClick={() => edit()}>取消</Button></Space>
        </Form>
      ) : <>
        <SettingRow title="账号总量" description={total
          ? `并发 ${total.maxConcurrency || '不限'} · RPM ${total.rpmLimit || '不限'} · TPM ${total.tpmLimit || '不限'}`
          : `继承${snapshot.live.providerDefault ? '供应商' : '网关账号'}默认并发：${snapshot.live.accountMax || '不限'}`}
          persistedValue={`当前账号并发 ${snapshot.live.accountMax || '不限'} · 系统上限 ${snapshot.live.systemMax || '不限'}`}
          control={controls('account', total)} />
        {modelLimits.map(row => <SettingRow key={row.modelId} title={row.modelId} description={`模型并发 ${row.maxConcurrency || '不限'}`} control={controls('model', row)} />)}
        <Button icon={<PlusOutlined />} disabled={saving} onClick={() => edit({ kind: 'model' })}>添加模型上限</Button>
      </>)}
    </SettingSection>
  );
}

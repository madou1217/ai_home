import { useCallback, useEffect, useState } from 'react';
import { InputNumber, Modal, Space } from 'antd';
import { SettingOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { HudIconButton } from '@/mobile/ui';
import { configAPI } from '@/services/api';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { useSettingsScope } from '@/features/settings/use-upstream-429-settings-scope';

/** The gateway's quota admission rule is global to the selected Server, not the filtered list. */
export default function AccountScheduling({ mobile = false }: { mobile?: boolean }) {
  const { scope } = useSettingsScope();
  const [editing, setEditing] = useState<number>();
  const open = () => setEditing(scope.generation);
  return (
    <>
      {mobile
        ? <HudIconButton icon={<SettingOutlined />} label="账号调度" onClick={open} />
        : <Button icon={<SettingOutlined />} onClick={open}>账号调度</Button>}
      {editing === scope.generation && <SchedulingDialog close={() => setEditing(undefined)} />}
    </>
  );
}

function SchedulingDialog({ close }: { close: () => void }) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [saved, setSaved] = useState<number>();
  const [value, setValue] = useState<number | null>(null);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const load = useCallback(async () => {
    setError('');
    setSaved(undefined);
    try {
      const threshold = await configAPI.getThreshold(target);
      if (!isCurrent()) return;
      setSaved(threshold);
      setValue(threshold);
    } catch (err) {
      if (isCurrent()) setError(err instanceof Error ? err.message : '读取调度阈值失败');
    }
  }, [target, isCurrent]);
  useEffect(() => { void load(); }, [load]);
  const valid = value !== null && Number.isInteger(value) && value >= 1 && value <= 100;
  const save = async () => {
    if (!valid || value === null || saving || saved === undefined || !isCurrent()) return;
    setSaving(true);
    try {
      await configAPI.updateThreshold(target, saved, value);
      if (isCurrent()) close();
    } catch (err) {
      if (isCurrent()) setError(err instanceof Error ? err.message : '保存调度阈值失败');
    } finally {
      setSaving(false);
    }
  };
  return (
    <Modal open title="账号调度" onCancel={close} onOk={save} okText="保存调度阈值" cancelText="取消"
      confirmLoading={saving} okButtonProps={{ disabled: !valid || saved === undefined || saved === value || !!error }}>
      <Space direction="vertical" size="middle">
        <span>对当前 Server 的所有账号生效。网关选取账号时，跳过已用额度达到阈值的账号，不中断正在执行的请求。</span>
        {error ? <InlineNote tone="error" action={<Button onClick={load}>重新读取</Button>}>{error}</InlineNote>
          : saved === undefined ? <span role="status">正在读取调度阈值…</span> : (
            <>
              <Space wrap>
                <label htmlFor="quota-used-threshold">已用额度达到</label>
                <InputNumber id="quota-used-threshold" min={1} max={100} precision={0} value={value}
                  disabled={saving} onChange={setValue} addonAfter="%" />
                <span>当前值 {saved}%</span>
              </Space>
              <span role="status">{valid && value !== null ? `剩余 ≤ ${100 - value}% 时暂停分配，额度恢复后再次参与调度。` : '请输入 1 到 100 的整数。'}</span>
            </>
          )}
      </Space>
    </Modal>
  );
}

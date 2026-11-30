import { useCallback, useEffect, useRef, useState } from 'react';
import { InputNumber, Popconfirm, Switch, message } from 'antd';
import { DeleteOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { SettingRow, SettingSection } from '@/components/ui/SettingSection';
import { translationAPI, type TranslationCacheResponse } from '@/services/api';
import { ACTIVE_CONTROL_PLANE_CHANGED_EVENT } from '@/services/control-plane-selection';
import { translationServerScope } from './translation-settings-store';

interface Props {
  enabled: boolean;
  days: number;
  onEnabled: (value: boolean) => void;
  onDays: (value: number) => void;
}

export default function TranslationCacheSettings({ enabled, days, onEnabled, onDays }: Props) {
  const [data, setData] = useState<TranslationCacheResponse | null>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState('');
  const revision = useRef(0);
  const confirmScope = useRef('');

  const load = useCallback(async (clear = false) => {
    const scope = translationServerScope();
    const id = ++revision.current;
    const current = () => id === revision.current && scope === translationServerScope();
    setBusy(true);
    setFailure('');
    try {
      const result = await (clear ? translationAPI.clearCache() : translationAPI.getCache());
      if (!current()) return;
      setData(result);
      if (clear) message.success('当前 Server 的译文缓存已清除');
    } catch {
      if (current()) setFailure('缓存服务暂不可用，请确认 Server 已更新');
    } finally {
      if (current()) setBusy(false);
    }
  }, []);

  useEffect(() => {
    const changed = () => { setData(null); void load(); };
    void load();
    window.addEventListener(ACTIVE_CONTROL_PLANE_CHANGED_EVENT, changed);
    return () => {
      revision.current++;
      window.removeEventListener(ACTIVE_CONTROL_PLANE_CHANGED_EVENT, changed);
    };
  }, [load]);

  return (
    <SettingSection
      title="统一译文缓存"
      description="同一 Server、相同授权与翻译参数共用持久化译文。未命中仍实时流式输出。"
    >
      <SettingRow
        title="启用持久化缓存"
        description="关闭后所有接入统一翻译接口的客户端停止读取和写入；已存缓存可单独清除。"
        control={<Switch aria-label="启用持久化缓存" checked={enabled} onChange={onEnabled} />}
      />
      <SettingRow
        title="最长保留时间"
        description="客户端可请求更短的有效期；过期结果自动清理。"
        control={<InputNumber aria-label="缓存保留天数" size="small" min={1} max={365} precision={0} value={days} addonAfter="天" onChange={(value) => { if (typeof value === 'number' && value >= 1 && value <= 365) onDays(value); }} />}
      />
      <SettingRow
        title="缓存占用"
        description={failure || '仅保存完整译文与请求指纹，不单独保存原文或 API Key；缓存上限 10,000 条 / 64 MiB。'}
        control={(
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <span role="status">{data ? data.cache.entries.toLocaleString() + ' 条 · ' + (data.cache.bytes / 1048576).toFixed(2) + ' MiB' : busy ? '读取中…' : '暂不可用'}</span>
            <Button appVariant="secondary" size="small" icon={<ReloadOutlined />} loading={busy} onClick={() => void load()}>刷新</Button>
            <Popconfirm title="清除当前 Server 的全部译文缓存？" description="不会删除翻译历史、模型配置或 API Key。" okText="清除" cancelText="取消" onOpenChange={(open) => { if (open) confirmScope.current = translationServerScope(); }} onConfirm={() => { if (confirmScope.current === translationServerScope()) return load(true); message.warning('Server 已切换，请重新确认'); }}>
              <Button appVariant="secondary" size="small" icon={<DeleteOutlined />} disabled={busy || !data}>清除全部</Button>
            </Popconfirm>
          </div>
        )}
      />
    </SettingSection>
  );
}

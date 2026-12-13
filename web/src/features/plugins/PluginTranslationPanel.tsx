import { useCallback, useEffect, useRef, useState } from 'react';
import { Empty, Input, Select, Space, Spin, Typography } from 'antd';
import { PlayCircleOutlined, ReloadOutlined, StopOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import TranslationProviderSettings, { providerDraftKey } from '@/features/translation/TranslationProviderSettings';
import { translationAPI } from '@/services/api';
import type { TranslationLanguage, TranslationProviderOption } from '@/types';
import { toolkitRequestError } from '@/components/toolkit/request-error';

export default function PluginTranslationPanel({ pluginId }: { pluginId: string }) {
  const [providers, setProviders] = useState<TranslationProviderOption[]>([]);
  const [languages, setLanguages] = useState<TranslationLanguage[]>([]);
  const [drafts, setDrafts] = useState<Record<string, Record<string, string>>>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState('');
  const [error, setError] = useState('');
  const [feedback, setFeedback] = useState('');
  const [text, setText] = useState('');
  const [target, setTarget] = useState('zh-Hans');
  const [output, setOutput] = useState('');
  const [running, setRunning] = useState(false);
  const request = useRef(0);
  const controller = useRef<AbortController | null>(null);

  const selectProviders = useCallback((catalog: TranslationProviderOption[]) => catalog.filter(item => item.metadata.pluginId === pluginId), [pluginId]);
  const load = useCallback(async () => {
    const revision = ++request.current;
    setLoading(true);
    setError('');
    try {
      const [catalog, availableLanguages] = await Promise.all([translationAPI.listProviders(), translationAPI.listLanguages()]);
      if (revision !== request.current) return;
      setProviders(selectProviders(catalog));
      setLanguages(availableLanguages.languages);
    } catch (reason) {
      if (revision === request.current) setError(toolkitRequestError(reason, '读取翻译插件失败'));
    } finally {
      if (revision === request.current) setLoading(false);
    }
  }, [selectProviders]);

  useEffect(() => { void load(); return () => { request.current++; controller.current?.abort(); }; }, [load]);

  const save = async (option: TranslationProviderOption, config: Record<string, string>) => {
    const provider = providerDraftKey(option);
    setSaving(provider);
    setError('');
    setFeedback('');
    try {
      setProviders(selectProviders(await translationAPI.saveProvider(option.id, config, option.metadata.pluginId)));
      setDrafts(current => ({ ...current, [provider]: {} }));
      setFeedback('配置已保存，可在下方发送翻译验证实际结果。');
    } catch (reason) {
      setError(toolkitRequestError(reason, '保存翻译插件配置失败'));
    } finally { setSaving(''); }
  };

  const translate = async () => {
    const provider = providers[0];
    if (!provider || controller.current || !text.trim()) return;
    const abort = new AbortController();
    controller.current = abort;
    setRunning(true);
    setError('');
    setOutput('');
    let completed = false;
    try {
      await translationAPI.stream({
        text: text.trim(), source: 'auto', target, targetPolicy: 'explicit', cache: false,
        provider: provider.id, operation: 'selection',
        routes: [{ id: 'plugin-verification', provider: provider.id, model: provider.values.model || provider.config.defaultModel || '', enabled: true, priority: 0, operations: ['selection'] }]
      }, { signal: abort.signal, onEvent: event => {
        if (event.type === 'delta') setOutput(current => current + event.content);
        if (event.type === 'done') { completed = true; setOutput(event.text); }
        if (event.type === 'error') throw new Error(event.message);
      } });
      if (!completed && !abort.signal.aborted) throw new Error('翻译流已结束，但未返回完整结果');
    } catch (reason) {
      if (!abort.signal.aborted) setError(toolkitRequestError(reason, '翻译失败'));
    } finally { controller.current = null; setRunning(false); }
  };

  if (loading && !providers.length) return <div role="status"><Spin size="small" /> 正在读取翻译插件…</div>;
  return <section aria-label="翻译插件业务操作">
    {error ? <InlineNote tone="error" action={<Button size="small" onClick={() => void load()}>重新读取</Button>}>{error}</InlineNote> : null}
    {feedback ? <InlineNote tone="success">{feedback}</InlineNote> : null}
    {providers.length ? <>
      <TranslationProviderSettings providers={providers} drafts={drafts} saving={saving} error=""
        onChange={(provider, field, value) => setDrafts(current => ({ ...current, [provider]: { ...current[provider], [field]: value } }))}
        onReset={provider => setDrafts(current => ({ ...current, [provider]: {} }))}
        onSave={(provider, config) => void save(provider, config)} onReload={() => void load()} />
      <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 20 }}>
        <Typography.Title level={4}>翻译并验证</Typography.Title>
        <Input.TextArea aria-label="待翻译文本" placeholder="输入一段文字，验证此插件的实际翻译结果" value={text} onChange={event => setText(event.target.value)} autoSize={{ minRows: 3, maxRows: 8 }} maxLength={10000} disabled={running} />
        <Space wrap>
          <Select aria-label="目标语言" value={target} onChange={setTarget} style={{ minWidth: 180 }} disabled={running}
            options={languages.filter(item => item.code !== 'auto').map(item => ({ value: item.code, label: item.label }))} />
          <Button type="primary" icon={<PlayCircleOutlined />} loading={running} disabled={!text.trim() || !providers[0].configured || !providers[0].executable || Boolean(saving)} onClick={() => void translate()}>使用此插件翻译</Button>
          {running ? <Button icon={<StopOutlined />} onClick={() => controller.current?.abort()}>停止</Button> : null}
        </Space>
        {output ? <Input.TextArea aria-label="翻译结果" readOnly value={output} autoSize={{ minRows: 3, maxRows: 12 }} /> : null}
      </Space>
    </> : <Empty description="插件已启用，但翻译引擎尚未加载" image={Empty.PRESENTED_IMAGE_SIMPLE}>
      <Button icon={<ReloadOutlined />} onClick={() => void load()}>重新读取</Button>
    </Empty>}
  </section>;
}

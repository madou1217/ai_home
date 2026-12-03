import { useEffect, useRef, useState } from 'react';
import { EnterOutlined, LoadingOutlined, TranslationOutlined } from '@ant-design/icons';
import type { MarkdownToolServices, MarkdownTranslationModel, TranslationOptions } from './markdown-insert-contract';
import styles from './MarkdownTools.module.css';

export default function MarkdownTranslation({ services, selection, onInsert }: {
  services: MarkdownToolServices;
  selection: string;
  onInsert: (value: string) => void;
}) {
  const [source, setSource] = useState(selection);
  const [target, setTarget] = useState('');
  const [languages, setLanguages] = useState<TranslationOptions['languages']>([]);
  const [models, setModels] = useState<MarkdownTranslationModel[]>([]);
  const [model, setModel] = useState<MarkdownTranslationModel>();
  const [preview, setPreview] = useState('');
  const [complete, setComplete] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const pending = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    services.translationOptions(controller.signal).then((options) => {
      if (controller.signal.aborted) return;
      const targetLanguage = options.target || options.languages[0]?.value;
      if (!targetLanguage) throw new Error('翻译服务未提供目标语言');
      setTarget(targetLanguage);
      setModels(options.models || []);
      setModel(undefined);
      setLanguages(options.languages.some((lang) => lang.value === targetLanguage) ? options.languages : [
        { value: targetLanguage, label: targetLanguage }, ...options.languages
      ]);
    }).catch((err) => {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '翻译设置读取失败');
    });
    return () => { controller.abort(); pending.current?.abort(); };
  }, [services]);

  function clear() {
    pending.current?.abort();
    setBusy(false); setComplete(false); setPreview(''); setError('');
  }

  async function translate() {
    clear();
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    try {
      const result = await services.translate(source, target, controller.signal, (text) => {
        if (!controller.signal.aborted) setPreview(text);
      }, model);
      if (controller.signal.aborted) return;
      if (!result.trim()) throw new Error('翻译服务返回了空译文');
      setPreview(result); setComplete(true);
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '翻译失败');
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  return <>
    <div className={styles.formBody}>
      <div className={styles.settingsGrid}>
        <label className={styles.field}>目标语言
          <select aria-label="目标语言" value={target} onChange={(event) => { clear(); setTarget(event.target.value); }}>
            {!target && <option value="">读取中…</option>}
            {languages.map((lang) => <option key={lang.value} value={lang.value}>{lang.label}</option>)}
          </select>
        </label>
        <label className={styles.field}>本次翻译模型
          <select aria-label="本次翻译模型" value={model ? models.indexOf(model) : -1}
            onChange={(event) => { clear(); setModel(models[Number(event.target.value)]); }}>
            <option value={-1}>使用翻译设置</option>
            {models.map((item, index) => <option key={JSON.stringify([item.provider, item.id])} value={index}>{item.id}{item.provider && ' · ' + item.provider}</option>)}
          </select>
        </label>
      </div>
      <div className={styles.translationGrid}>
        <label className={styles.field}>原文
          <textarea data-md-initial="" aria-label="原文" placeholder="选择文档中的文字，或在这里输入原文" value={source} onChange={(event) => { clear(); setSource(event.target.value); }} />
        </label>
        <label className={styles.field}>译文预览
          <textarea readOnly aria-label="译文预览" aria-busy={busy} value={preview} placeholder={busy ? '正在翻译…' : '译文将在这里显示'} />
        </label>
      </div>
      {error && <p role="alert" className={styles.error}>{error}</p>}
    </div>
    <footer className={styles.actions}>
      <button type="button" className={complete ? styles.secondary : styles.primary} disabled={!source.trim() || !target || busy} onClick={() => void translate()}>
        {busy ? <LoadingOutlined aria-hidden="true" /> : <TranslationOutlined aria-hidden="true" />}{busy ? '翻译中…' : '翻译'}
      </button>
      <button type="button" className={complete ? styles.primary : styles.secondary} disabled={!complete} onClick={() => onInsert(preview)}><EnterOutlined aria-hidden="true" />插入译文</button>
    </footer>
  </>;
}

import { useEffect, useRef, useState } from 'react';
import type { MarkdownToolServices, TranslationOptions } from './markdown-insert-contract';
import styles from './MarkdownTools.module.css';

export default function MarkdownTranslation({ services, selection, onInsert }: {
  services: MarkdownToolServices;
  selection: string;
  onInsert: (value: string) => void;
}) {
  const [source, setSource] = useState(selection);
  const [target, setTarget] = useState('');
  const [languages, setLanguages] = useState<TranslationOptions['languages']>([]);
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
      });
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
    <label>原文<textarea autoFocus={!source} placeholder="选择文档中的文字，或在这里输入原文" value={source} onChange={(event) => { clear(); setSource(event.target.value); }} /></label>
    <div className={styles.filters}>
      <label>目标语言 <select aria-label="目标语言" value={target} onChange={(event) => { clear(); setTarget(event.target.value); }}>
        {!target && <option value="">读取中…</option>}
        {languages.map((lang) => <option key={lang.value} value={lang.value}>{lang.label}</option>)}
      </select></label>
      <button type="button" disabled={!source.trim() || !target || busy} onClick={() => void translate()}>{busy ? '翻译中…' : '翻译'}</button>
    </div>
    {(preview || complete) && <label>译文预览<textarea readOnly value={preview} /></label>}
    {error && <p role="alert" className={styles.error}>{error}</p>}
    <div className={styles.actions}><button type="button" disabled={!complete} onClick={() => onInsert(preview)}>插入译文</button></div>
  </>;
}

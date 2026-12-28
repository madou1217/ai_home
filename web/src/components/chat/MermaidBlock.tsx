import { memo, useCallback, useEffect, useId, useRef, useState } from 'react';
import { CodeOutlined, CompressOutlined, CopyOutlined, ExpandOutlined, NodeIndexOutlined, ZoomInOutlined, ZoomOutOutlined } from '@ant-design/icons';
import { Modal, message } from 'antd';
import { readThemeMode } from '@/services/theme-mode';
import { writeClipboardText } from '@/utils/clipboard';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import { useContentMorph } from '@/hooks/use-content-morph';
import CodeBlock from './CodeBlock';
import MermaidViewport, { type MermaidViewportHandle } from './MermaidViewport';
import styles from './message-bubble.module.css';

// ```mermaid 代码块渲染成流程图。mermaid 体积大，只在消息里真的出现图时才按需加载；
// 流式输出期间源码不完整会解析失败，此时保持上一次成功的图，再给源码兜底，不闪错误。
type MermaidApi = typeof import('mermaid')['default'];
let mermaidPromise: Promise<MermaidApi> | null = null;
let renderSeq = 0;

function loadMermaid(): Promise<MermaidApi> {
  mermaidPromise ??= import('mermaid').then((module) => module.default);
  return mermaidPromise;
}

// mermaid 的解析错误是多行（位置 + 指针 + 期望 token），只取前两段非空行给用户看。
function summarizeError(error: string): string {
  return error.split('\n').map((line) => line.trim()).filter((line) => line && !/^[-^\s]+$/.test(line))
    .slice(0, 2).join(' ').slice(0, 200);
}

function isDarkTheme(): boolean {
  return readThemeMode() === 'dark' || document.body.classList.contains('dark');
}

export async function renderMermaid(code: string, dark: boolean, fit = true): Promise<string> {
  const mermaid = await loadMermaid();
  mermaid.initialize({
    startOnLoad: false,
    // strict：禁用 click/href 回调与 HTML 标签，模型输出的图不能执行脚本。
    securityLevel: 'strict',
    theme: 'base',
    themeVariables: {
      background: 'transparent',
      mainBkg: dark ? '#243028' : '#f4f7f2',
      nodeBorder: dark ? '#4a5c50' : '#cfd9cf',
      primaryColor: dark ? '#243028' : '#f4f7f2',
      primaryTextColor: dark ? '#e1e7df' : '#263b34',
      primaryBorderColor: dark ? '#4a5c50' : '#cfd9cf',
      secondaryColor: dark ? '#2b3a31' : '#e8efe7',
      tertiaryColor: dark ? '#223029' : '#f7f9f5',
      lineColor: dark ? '#9fb3a5' : '#6b7a70',
      textColor: dark ? '#e1e7df' : '#263b34',
      nodeTextColor: dark ? '#e1e7df' : '#263b34',
      edgeLabelBackground: dark ? '#1b241f' : '#fffefa',
      clusterBkg: dark ? '#202b24' : '#f5f8f3',
      clusterBorder: dark ? '#3d4d42' : '#d5ded4',
      titleColor: dark ? '#e1e7df' : '#263b34',
      fontFamily: '-apple-system, BlinkMacSystemFont, "Inter", "PingFang SC", sans-serif',
      fontSize: '14px',
      noteBkgColor: dark ? '#2b3a31' : '#f6f0d9',
      noteTextColor: dark ? '#e1e7df' : '#263b34',
      noteBorderColor: dark ? '#4a5c50' : '#d8cfa8',
    },
    flowchart: { htmlLabels: false, curve: 'linear', useMaxWidth: fit, nodeSpacing: 36, rankSpacing: 48, padding: 14, diagramPadding: 12 },
    sequence: { useMaxWidth: true },
  });
  await mermaid.parse(code);
  renderSeq += 1;
  const { svg } = await mermaid.render(`aih-mermaid-${renderSeq}`, code);
  return svg;
}

function useThemeVersion(): boolean {
  const [dark, setDark] = useState(isDarkTheme);
  useEffect(() => {
    const observer = new MutationObserver(() => setDark(isDarkTheme()));
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'class'] });
    observer.observe(document.body, { attributes: true, attributeFilter: ['class'] });
    return () => observer.disconnect();
  }, []);
  return dark;
}

interface Props {
  readonly code: string;
  readonly variant?: 'chat' | 'document';
}

export const MermaidBlock = memo(function MermaidBlock({ code, variant = 'chat' }: Props) {
  const source = code.trim();
  const documentVariant = variant === 'document';
  const dark = useThemeVersion();
  const [svg, setSvg] = useState('');
  const [error, setError] = useState('');
  const [showSource, setShowSource] = useState(false);
  const morphRef = useRef<HTMLDivElement | null>(null);
  useContentMorph(morphRef, showSource);
  const [zoomed, setZoomed] = useState(false);
  const titleId = useId();
  const viewport = useRef<MermaidViewportHandle>(null);
  const latest = useRef(0);

  useEffect(() => {
    if (!source) return undefined;
    const ticket = ++latest.current;
    // 流式期间源码逐字增长，稍等再渲染，避免每个 token 都重排一次。
    const timer = window.setTimeout(() => {
      renderMermaid(source, dark, !documentVariant).then((next) => {
        if (ticket !== latest.current) return;
        setSvg(next);
        setError('');
      }).catch((reason: unknown) => {
        if (ticket !== latest.current) return;
        setError(reason instanceof Error ? reason.message : String(reason));
      });
    }, 240);
    return () => window.clearTimeout(timer);
  }, [source, dark, documentVariant]);

  const onCopy = useCallback(() => {
    writeClipboardText(source).then(() => message.success('图源码已复制', 1))
      .catch(() => message.error('复制失败，请手动选择'));
  }, [source]);

  // 首次就解析失败（语法错或尚未输出完）：直接按代码块显示，不留空白框。
  if (!svg) {
    return (
      <div className={styles.mermaidPending} data-error={error ? 'true' : undefined}>
        <CodeBlock code={source} language="mermaid" variant={documentVariant ? 'document' : 'hud'} />
        {error
          ? <div className={styles.mermaidStale} role="status">流程图解析失败，已显示源码。{summarizeError(error)}</div>
          : <span className={styles.mermaidPendingHint}>正在生成流程图…</span>}
      </div>
    );
  }

  if (documentVariant) {
    return (
      <figure className={styles.mermaidBlock} data-variant="document" aria-label="流程图">
        <figcaption className={styles.mermaidDocumentHeader}>
          <span className={styles.mermaidDocumentTitle}>流程图</span>
          <span className={styles.mermaidDocumentActions}>
            <button type="button" onClick={() => viewport.current?.zoomOut()} aria-label="缩小" title="缩小"><ZoomOutOutlined /></button>
            <button type="button" onClick={() => viewport.current?.zoomIn()} aria-label="放大" title="放大"><ZoomInOutlined /></button>
            <button type="button" onClick={() => viewport.current?.reset()} aria-label="适应窗口" title="适应窗口"><CompressOutlined /></button>
            <span className={styles.mermaidDocumentDivider} aria-hidden />
            <button type="button" onClick={onCopy} aria-label="复制图源码" title="复制源码"><CopyOutlined /></button>
            <button type="button" onClick={() => setZoomed(true)} aria-label="全屏查看" title="全屏查看"><ExpandOutlined /></button>
          </span>
        </figcaption>
        <MermaidViewport ref={viewport} svg={svg} />
        {error ? <div className={styles.mermaidStale} role="status">源码有误，显示的是上一次成功的图。{summarizeError(error)}</div> : null}
        <Modal open={zoomed} onCancel={() => setZoomed(false)} footer={null} width="min(1200px, 96vw)" title="流程图" destroyOnClose>
          <MermaidViewport svg={svg} modal />
        </Modal>
      </figure>
    );
  }

  return (
    <figure className={styles.mermaidBlock} aria-labelledby={titleId}>
      <figcaption className={styles.mermaidHeader}>
        <span id={titleId} className={styles.mermaidTitle}><NodeIndexOutlined aria-hidden /> 流程图</span>
        <span className={styles.mermaidActions}>
          <LiquidSegmented
            size="xs"
            options={[
              { value: 'graph', label: '流程图', icon: <NodeIndexOutlined aria-hidden />, ariaLabel: '查看图', title: '查看图' },
              { value: 'source', label: '源码', icon: <CodeOutlined />, ariaLabel: '查看源码', title: '查看源码' },
            ]}
            value={showSource ? 'source' : 'graph'}
            onChange={(next) => setShowSource(next === 'source')}
            ariaLabel="流程图显示模式"
          />
          <button type="button" onClick={onCopy} aria-label="复制图源码" title="复制源码"><CopyOutlined /></button>
          <button type="button" onClick={() => setZoomed(true)} aria-label="放大查看" title="放大查看"><ExpandOutlined /></button>
        </span>
      </figcaption>
      <div ref={morphRef} className={styles.mermaidMorphBody}>
        {showSource ? (
          <CodeBlock key="source" code={source} language="mermaid" />
        ) : (
          <div key="graph" className={styles.mermaidCanvas} role="img" aria-label="流程图"
            // svg 由 mermaid 在 securityLevel=strict 下生成（已消毒）。
            dangerouslySetInnerHTML={{ __html: svg }} />
        )}
      </div>
      {error ? <div className={styles.mermaidStale} role="status">源码有误，显示的是上一次成功的图。{summarizeError(error)}</div> : null}
      <Modal open={zoomed} onCancel={() => setZoomed(false)} footer={null} width="min(1200px, 96vw)" title="流程图" destroyOnClose>
        <div className={`${styles.mermaidCanvas} ${styles.mermaidCanvasZoomed}`} dangerouslySetInnerHTML={{ __html: svg }} />
      </Modal>
    </figure>
  );
});

export default MermaidBlock;

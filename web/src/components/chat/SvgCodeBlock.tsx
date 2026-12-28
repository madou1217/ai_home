import { useEffect, useMemo, useRef, useState } from 'react';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import { useContentMorph } from '@/hooks/use-content-morph';
import { useSpringPop } from '@/hooks/use-spring-pop';
import {
  CheckOutlined,
  CodeOutlined,
  CopyOutlined,
  DownloadOutlined,
  ExpandOutlined,
  EyeOutlined,
} from '@ant-design/icons';
import { Image, Modal, message } from 'antd';
import { writeClipboardText } from '@/utils/clipboard';
import CodeBlock from './CodeBlock';
import { normalizeSvgMarkup } from './file-preview-utils';
import styles from './message-bubble.module.css';

interface Props {
  code: string;
}

function sanitizeSvgFilename(title: string) {
  const cleaned = title
    .replace(/[\\/:*?"<>|]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, 48);
  return `${cleaned || 'graphic'}.svg`;
}

function buildScriptedSvgDocument(markup: string, title: string) {
  return `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>${title.replace(/</g, '&lt;').replace(/>/g, '&gt;') || 'SVG 预览'}</title>
  <style>
    html, body {
      margin: 0;
      width: 100%;
      height: 100%;
      overflow: hidden;
      display: grid;
      place-items: center;
      background: transparent;
    }
    svg {
      display: block;
      max-width: 100%;
      max-height: 100%;
      width: auto;
      height: auto;
    }
  </style>
</head>
<body>${markup}</body>
</html>`;
}

export default function SvgCodeBlock({ code }: Props) {
  const [viewMode, setViewMode] = useState<'preview' | 'code'>('preview');
  const [previewOpen, setPreviewOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const copyBtnRef = useRef<HTMLButtonElement | null>(null);
  useContentMorph(bodyRef, viewMode);
  useSpringPop(copyBtnRef, copied);

  const normalized = useMemo(() => normalizeSvgMarkup(code), [code]);
  const blobUrl = useMemo(() => {
    if (normalized.hasScript || typeof URL === 'undefined' || typeof Blob === 'undefined') {
      return '';
    }
    const blob = new Blob([normalized.markup], { type: 'image/svg+xml;charset=utf-8' });
    return URL.createObjectURL(blob);
  }, [normalized.hasScript, normalized.markup]);

  useEffect(() => {
    if (!blobUrl) return undefined;
    return () => {
      URL.revokeObjectURL(blobUrl);
    };
  }, [blobUrl]);

  const scriptedDoc = useMemo(() => (
    normalized.hasScript ? buildScriptedSvgDocument(normalized.markup, normalized.title) : ''
  ), [normalized.hasScript, normalized.markup, normalized.title]);

  const sizeBadge = normalized.width && normalized.height
    ? `SVG · ${Math.round(normalized.width)}×${Math.round(normalized.height)}`
    : 'SVG';

  const handleCopy = () => {
    if (copied) return;
    writeClipboardText(code).then(() => {
      setCopied(true);
      message.success('SVG 源码已复制', 1);
      window.setTimeout(() => setCopied(false), 1600);
    }).catch(() => message.error('复制失败，请手动选择源码'));
  };

  const handleDownload = () => {
    try {
      const blob = new Blob([normalized.markup], { type: 'image/svg+xml;charset=utf-8' });
      const href = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = href;
      link.download = sanitizeSvgFilename(normalized.title);
      document.body.appendChild(link);
      link.click();
      document.body.removeChild(link);
      window.setTimeout(() => URL.revokeObjectURL(href), 1000);
    } catch {
      message.error('下载 SVG 失败');
    }
  };

  return (
    <div className={styles.svgBlockContainer}>
      <div className={styles.htmlBlockHeader}>
        <div className={styles.htmlBlockTabs}>
          <LiquidSegmented
            options={[
              { value: 'preview', label: '预览', icon: <EyeOutlined /> },
              { value: 'code', label: '源码', icon: <CodeOutlined /> },
            ]}
            value={viewMode}
            onChange={setViewMode}
            ariaLabel="SVG 视图切换"
          />
          <span className={styles.svgMetaBadge}>{sizeBadge}</span>
        </div>

        <div className={styles.htmlBlockActions}>
          {viewMode === 'preview' ? (
            <button
              type="button"
              className={styles.htmlBlockActionBtn}
              title="放大预览 SVG"
              onClick={() => setPreviewOpen(true)}
            >
              <ExpandOutlined /> 放大预览
            </button>
          ) : null}
          <button
            type="button"
            className={styles.htmlBlockActionBtn}
            title="下载 SVG 文件"
            onClick={handleDownload}
          >
            <DownloadOutlined /> 下载 SVG
          </button>
          <button
            ref={copyBtnRef}
            type="button"
            className={styles.htmlBlockActionBtn}
            onClick={handleCopy}
          >
            {copied ? <CheckOutlined /> : <CopyOutlined />} {copied ? '已复制' : '复制源码'}
          </button>
        </div>
      </div>

      <div ref={bodyRef} className={styles.htmlBlockBody}>
        {viewMode === 'preview' ? (
          normalized.hasScript ? (
            <div className={styles.svgPreviewStage}>
              <div
                className={styles.svgScriptStage}
                style={normalized.aspectRatio ? { aspectRatio: String(normalized.aspectRatio) } : undefined}
              >
                <iframe
                  className={styles.svgScriptFrame}
                  title={normalized.title || 'SVG Preview'}
                  sandbox="allow-scripts"
                  srcDoc={scriptedDoc}
                />
              </div>
              <Modal
                open={previewOpen}
                onCancel={() => setPreviewOpen(false)}
                footer={null}
                width="min(1160px, 94vw)"
                title={normalized.title || 'SVG 预览'}
                destroyOnClose
              >
                <div
                  className={styles.svgScriptModalStage}
                  style={normalized.aspectRatio ? { aspectRatio: String(normalized.aspectRatio) } : undefined}
                >
                  <iframe
                    className={styles.svgScriptFrame}
                    title={normalized.title || 'SVG Lightbox'}
                    sandbox="allow-scripts"
                    srcDoc={scriptedDoc}
                  />
                </div>
              </Modal>
            </div>
          ) : (
            <div className={styles.svgPreviewStage}>
              <Image
                src={blobUrl}
                alt={normalized.title || 'SVG 预览'}
                className={styles.svgPreviewImage}
                preview={{
                  visible: previewOpen,
                  onVisibleChange: setPreviewOpen,
                  mask: (
                    <span className={styles.imagePreviewMask}>
                      <ExpandOutlined /> 放大预览
                    </span>
                  ),
                }}
              />
            </div>
          )
        ) : (
          <CodeBlock code={code} language="xml" className={styles.embeddedCodeBlock} />
        )}
      </div>
    </div>
  );
}

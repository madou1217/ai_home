import { useCallback, useRef, useState, type CSSProperties, type PointerEvent } from 'react';
import { AppstoreOutlined, CodeOutlined, FolderOpenOutlined } from '@ant-design/icons';
import { examples } from './markdown-examples';
import { MarkdownExampleSheet } from './MarkdownPublicationActions';
import { STUDIO_FEATURED_TEMPLATES } from './studio-visuals';
import styles from './MarkdownStudioWelcome.module.css';

interface Props {
  busy: boolean;
  onPickTemplate: (template: { fileName: string; content: string }) => Promise<void>;
  onBrowse: () => void;
  onOpenSplit: () => void;
}

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined') return true;
  try {
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  } catch {
    return false;
  }
}

export default function MarkdownStudioWelcome({
  busy,
  onPickTemplate,
  onBrowse,
  onOpenSplit,
}: Props) {
  const [sheetOpen, setSheetOpen] = useState(false);
  const canTiltRef = useRef<boolean | null>(null);

  const handleCardMove = useCallback((event: PointerEvent<HTMLButtonElement>) => {
    if (canTiltRef.current === null) {
      canTiltRef.current = typeof window !== 'undefined'
        && window.matchMedia('(hover: hover) and (pointer: fine)').matches
        && !prefersReducedMotion();
    }
    if (!canTiltRef.current) return;
    const card = event.currentTarget;
    const rect = card.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    const px = (event.clientX - rect.left) / rect.width;
    const py = (event.clientY - rect.top) / rect.height;
    const rx = ((0.5 - py) * 7).toFixed(2);
    const ry = ((px - 0.5) * 7).toFixed(2);
    card.style.setProperty('--tilt-x', `${rx}deg`);
    card.style.setProperty('--tilt-y', `${ry}deg`);
    card.style.setProperty('--glare-x', `${Math.round(px * 100)}%`);
    card.style.setProperty('--glare-y', `${Math.round(py * 100)}%`);
  }, []);

  const handleCardLeave = useCallback((event: PointerEvent<HTMLButtonElement>) => {
    const card = event.currentTarget;
    card.style.removeProperty('--tilt-x');
    card.style.removeProperty('--tilt-y');
    card.style.removeProperty('--glare-x');
    card.style.removeProperty('--glare-y');
  }, []);

  const pickByName = (name: string) => {
    const example = examples.find((entry) => entry.name === name);
    if (!example) return;
    void onPickTemplate({ fileName: `${example.name}.md`, content: `${example.text}\n` });
  };

  return (
    <section className={styles.welcome} aria-label="视觉模板画布">
      <div className={styles.header}>
        <div className={styles.titleBlock}>
          <span className={styles.eyebrow}>SYS // SPATIAL CANVAS</span>
          <h2>从视觉画布启动创作</h2>
        </div>
        <div className={styles.quickActions}>
          <button type="button" className={styles.quickBtn} disabled={busy} onClick={onBrowse}>
            <FolderOpenOutlined aria-hidden="true" />
            <span>打开本地 .md</span>
          </button>
          <button type="button" className={styles.quickBtn} disabled={busy} onClick={onOpenSplit}>
            <CodeOutlined aria-hidden="true" />
            <span>双栏源码</span>
          </button>
          <button type="button" className={styles.quickBtnPrimary} disabled={busy} onClick={() => setSheetOpen(true)}>
            <AppstoreOutlined aria-hidden="true" />
            <span>全部 {examples.length} 个模板</span>
          </button>
        </div>
      </div>

      <div className={styles.deck}>
        {STUDIO_FEATURED_TEMPLATES.map((tpl, index) => (
          <button
            key={tpl.exampleName}
            type="button"
            disabled={busy}
            className={styles.card}
            data-accent={tpl.accent}
            style={{ '--card-delay': `${index * 45}ms` } as CSSProperties}
            onPointerMove={handleCardMove}
            onPointerLeave={handleCardLeave}
            onClick={() => pickByName(tpl.exampleName)}
          >
            <span className={styles.media}>
              <img src={tpl.cover} alt="" draggable={false} loading="eager" />
              <span className={styles.mediaScrim} aria-hidden="true" />
              <span className={styles.cardTag}>{tpl.tag}</span>
            </span>
            <span className={styles.glare} aria-hidden="true" />
            <span className={styles.body}>
              <strong>{tpl.title}</strong>
              <small>{tpl.subtitle}</small>
              <span className={styles.badges}>
                {tpl.badges.map((badge) => (
                  <em key={badge}>{badge}</em>
                ))}
              </span>
            </span>
          </button>
        ))}
      </div>

      {sheetOpen && (
        <MarkdownExampleSheet
          create={onPickTemplate}
          close={() => setSheetOpen(false)}
        />
      )}
    </section>
  );
}

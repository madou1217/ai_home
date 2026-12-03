import { useCallback, useEffect, useRef, useState } from 'react';
import { AppstoreOutlined, DownOutlined, EnterOutlined, FileOutlined, FileTextOutlined, InboxOutlined, LinkOutlined, LoadingOutlined, PictureOutlined, PushpinFilled, ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import type { MarkdownClip, MarkdownClipCursor, MarkdownClipKind, MarkdownToolServices } from './markdown-insert-contract';
import styles from './MarkdownTools.module.css';

const kinds: Record<MarkdownClipKind, string> = { text: '文本', link: '链接', image: '图片', file: '文件' };
const icons = { text: FileTextOutlined, link: LinkOutlined, image: PictureOutlined, file: FileOutlined };
const pageSize = 40;

function follows(item: MarkdownClipCursor, after: MarkdownClipCursor) {
  if (item.pinned !== after.pinned) return !item.pinned;
  if (item.lastSeenAtMs !== after.lastSeenAtMs) return item.lastSeenAtMs < after.lastSeenAtMs;
  return item.id > after.id;
}

export default function MarkdownClipboardPicker({ services, onInsert }: {
  services: MarkdownToolServices;
  onInsert: (value: string) => void;
}) {
  const [q, setQuery] = useState('');
  const [kind, setKind] = useState<MarkdownClipKind>();
  const [items, setItems] = useState<MarkdownClip[]>([]);
  const [loading, setLoading] = useState(true);
  const [more, setMore] = useState(false);
  const [reading, setReading] = useState('');
  const [error, setError] = useState('');
  const request = useRef<AbortController | null>(null);
  const contentRequest = useRef<AbortController | null>(null);
  const cursor = useRef<MarkdownClipCursor>();
  const legacy = useRef(false);

  const list = useCallback(async (after?: MarkdownClipCursor) => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setLoading(true);
    setError('');
    try {
      const query = { kind, q: q.trim() || undefined };
      let page = after && legacy.current ? [] : await services.listClips({ ...query, limit: pageSize + 1, after }, controller.signal);
      // Older AIH servers ignore the compound cursor. Include its millisecond and
      // filter locally so entries sharing a timestamp are not silently skipped.
      if (after && (legacy.current || page.some((item) => !follows(item, after)))) {
        legacy.current = true;
        const limit = 200;
        const rows = await services.listClips({
          ...query, limit, before: after.pinned ? undefined : after.lastSeenAtMs + 1
        }, controller.signal);
        page = rows.filter((item) => follows(item, after));
        if (rows.length === limit && page.length <= pageSize) {
          throw new Error('当前 AIH Server 版本无法区分这批记录的分页位置。可先按关键词筛选，或升级服务端继续浏览。');
        }
      }
      if (controller.signal.aborted) return;
      const visible = page.slice(0, pageSize);
      cursor.current = visible[visible.length - 1];
      setMore(page.length > pageSize);
      setItems((old) => {
        const merged = new Map((after ? old : []).map((clip) => [clip.id, clip]));
        visible.forEach((clip) => merged.set(clip.id, clip));
        return [...merged.values()];
      });
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '无法读取剪贴板');
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [kind, q, services]);

  useEffect(() => {
    setItems([]); setMore(false); setLoading(true); setError(''); setReading('');
    cursor.current = undefined;
    const timer = window.setTimeout(() => void list(), q ? 180 : 0);
    return () => {
      window.clearTimeout(timer);
      request.current?.abort();
      contentRequest.current?.abort();
    };
  }, [list, q]);

  async function insert(clip: MarkdownClip) {
    contentRequest.current?.abort();
    const controller = new AbortController();
    contentRequest.current = controller;
    setReading(clip.id); setError('');
    try {
      const value = await services.readClip(clip, controller.signal);
      if (controller.signal.aborted) return;
      if (!value) throw new Error('这条记录没有可插入的内容');
      onInsert(value);
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '无法插入剪贴板内容');
    } finally {
      if (!controller.signal.aborted) setReading('');
    }
  }

  async function openManager() {
    try { await services.openClipboard(); }
    catch (err) { setError(err instanceof Error ? err.message : '无法打开剪贴板管理'); }
  }

  return <>
    <div className={styles.filters}>
      <label className={styles.searchInput}><SearchOutlined aria-hidden="true" />
        <input data-md-initial="" type="search" aria-label="搜索剪贴板" placeholder="搜索内容或文件路径" value={q} onChange={(event) => setQuery(event.target.value)} />
      </label>
      <select aria-label="剪贴板类型" value={kind || ''} onChange={(event) => setKind((event.target.value || undefined) as MarkdownClipKind | undefined)}>
        <option value="">全部类型</option>
        {Object.entries(kinds).map(([key, value]) => <option key={key} value={key}>{value}</option>)}
      </select>
    </div>
    <div className={styles.results} role="group" aria-label="剪贴板候选" aria-busy={loading}>
      {items.map((item) => {
        const Icon = icons[item.kind] || FileOutlined;
        return <button type="button" key={item.id} data-md-result="" className={styles.clip} disabled={Boolean(reading)} onClick={() => void insert(item)}>
          <span className={styles.resultMark} aria-hidden="true">
            {item.kind === 'image' && item.thumbnailDataUrl?.startsWith('data:image/')
              ? <img alt="" src={item.thumbnailDataUrl} /> : <Icon />}
          </span>
          <span className={styles.description}>
            <span>{item.preview || item.files?.join(' · ') || kinds[item.kind]}</span>
            <small>{item.pinned && <PushpinFilled aria-label="置顶" />}
              {[kinds[item.kind], item.sourceApp, item.sourceDevice, item.lastSeenAtMs && new Date(item.lastSeenAtMs).toLocaleString()].filter(Boolean).join(' · ')}
            </small>
          </span>
          <span className={styles.insert} aria-label={reading === item.id ? '读取中' : '插入'}>{reading === item.id ? <LoadingOutlined aria-hidden="true" /> : <EnterOutlined aria-hidden="true" />}</span>
        </button>;
      })}
      {loading && <p role="status" className={styles.status}><LoadingOutlined aria-hidden="true" />正在读取剪贴板…</p>}
      {!loading && !error && !items.length && <p role="status" className={styles.status}><InboxOutlined aria-hidden="true" />{q || kind ? '没有符合条件的记录' : '剪贴板暂无记录'}</p>}
    </div>
    {error && <p role="alert" className={styles.error}>{error}</p>}
    <footer className={styles.actions}>
      <button className={styles.secondary} type="button" onClick={() => void openManager()}><AppstoreOutlined aria-hidden="true" />剪贴板管理</button>
      {(more || (error && !items.length)) && <button className={styles.secondary} type="button" disabled={loading || Boolean(reading)} onClick={() => void list(cursor.current)}>
        {items.length ? <DownOutlined aria-hidden="true" /> : <ReloadOutlined aria-hidden="true" />}{items.length ? '加载更多' : '重试'}
      </button>}
      {items.length > 0 && <span className={styles.keyHint}><kbd>↑</kbd><kbd>↓</kbd>选择 <kbd>↵</kbd>插入</span>}
    </footer>
  </>;
}

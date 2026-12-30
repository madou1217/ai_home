import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Input,
  Modal,
  Popconfirm,
  Popover,
  Select,
  Space,
  Spin,
  Switch,
  Tooltip
} from 'antd';
import Button from '@/components/ui/AppButton';
import AnimatedValue from '@/components/ui/AnimatedValue';
import PageScaffold from '@/components/ui/PageScaffold';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import HudStateView from '@/components/hud/HudStateView';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { writeClipboardText } from '@/utils/clipboard';
import {
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EyeOutlined,
  FileTextOutlined,
  FolderOutlined,
  LinkOutlined,
  PictureOutlined,
  PushpinFilled,
  PushpinOutlined,
  ReloadOutlined,
  SearchOutlined,
  StarFilled,
  SyncOutlined
} from '@ant-design/icons';
import {
  clipboardAPI,
  extractClipboardErrorMessage,
  type ClipboardItem as ClipboardEntry,
  type ClipboardItemDetail,
  type ClipboardKind,
  type ClipboardServerProfile,
  type ClipboardSettings,
  type ClipboardSettingsPatch,
  type ClipboardStatus
} from './clipboard-api';
import { guardedWebUiEventSource, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import ClipboardTransportPanel from './ClipboardTransportPanel';
import styles from './clipboard.module.css';

type KindFilter = 'all' | ClipboardKind;

interface InlineFeedback {
  tone: 'secondary' | 'danger';
  text: string;
}

const KIND_OPTIONS: Array<{ label: string; value: KindFilter }> = [
  { label: '全部', value: 'all' },
  { label: '文本', value: 'text' },
  { label: '链接', value: 'link' },
  { label: '图片', value: 'image' },
  { label: '文件', value: 'file' }
];

const KIND_LABELS: Record<ClipboardKind, string> = {
  text: '文本',
  link: '链接',
  image: '图片',
  file: '文件'
};

function renderKindIcon(kind: ClipboardKind) {
  switch (kind) {
    case 'link':
      return <LinkOutlined className={styles.kindIcon} />;
    case 'image':
      return <PictureOutlined className={styles.kindIcon} />;
    case 'file':
      return <FolderOutlined className={styles.kindIcon} />;
    case 'text':
    default:
      return <FileTextOutlined className={styles.kindIcon} />;
  }
}

function formatRelativeTimeZh(tsMs: number, nowMs: number): string {
  if (!tsMs || tsMs <= 0) return '-';
  const diffMs = Math.max(0, nowMs - tsMs);
  const minuteMs = 60 * 1000;
  const hourMs = 60 * minuteMs;
  if (diffMs < minuteMs) return '刚刚';
  if (diffMs < hourMs) return `${Math.floor(diffMs / minuteMs)} 分钟前`;

  const date = new Date(tsMs);
  const now = new Date(nowMs);
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const startOfYesterday = startOfToday - 24 * hourMs;

  if (tsMs >= startOfToday) {
    return `${Math.floor(diffMs / hourMs)} 小时前`;
  }
  if (tsMs >= startOfYesterday) {
    return '昨天';
  }
  const mm = String(date.getMonth() + 1).padStart(2, '0');
  const dd = String(date.getDate()).padStart(2, '0');
  if (date.getFullYear() === now.getFullYear()) {
    return `${mm}-${dd}`;
  }
  return `${date.getFullYear()}-${mm}-${dd}`;
}

function formatByteSize(bytes: number): string {
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
  }
  if (bytes >= 1024) {
    return `${(bytes / 1024).toFixed(1)} KiB`;
  }
  return `${bytes} B`;
}

function isSafeHttpUrl(raw: string | undefined): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed || /[\s\r\n]/.test(trimmed)) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.href;
    }
    return null;
  } catch {
    return null;
  }
}

function extensionForMime(mime: string): string {
  const clean = mime.split(';')[0].trim().toLowerCase();
  if (clean === 'image/jpeg') return 'jpg';
  if (clean === 'image/webp') return 'webp';
  if (clean === 'image/gif') return 'gif';
  return 'png';
}

async function blobToPngBlob(source: Blob): Promise<Blob> {
  const url = URL.createObjectURL(source);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error('图片解码失败'));
      el.src = url;
    });
    const canvas = document.createElement('canvas');
    canvas.width = img.naturalWidth || img.width;
    canvas.height = img.naturalHeight || img.height;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('浏览器不支持画布转换');
    ctx.drawImage(img, 0, 0);
    return await new Promise<Blob>((resolve, reject) => {
      canvas.toBlob((out) => {
        if (out) resolve(out);
        else reject(new Error('PNG 转换失败'));
      }, 'image/png');
    });
  } finally {
    URL.revokeObjectURL(url);
  }
}

export default function ClipboardWorkspace() {
  const [status, setStatus] = useState<ClipboardStatus | null>(null);
  const [settings, setSettings] = useState<ClipboardSettings | null>(null);
  const [servers, setServers] = useState<ClipboardServerProfile[]>([]);
  const [items, setItems] = useState<ClipboardEntry[]>([]);
  const [selectedId, setSelectedId] = useState<string>('');
  const [detail, setDetail] = useState<ClipboardItemDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);

  const [kindFilter, setKindFilter] = useState<KindFilter>('all');
  const [searchInput, setSearchInput] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');

  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const searchRef = useRef<{ focus: () => void } | null>(null);
  const [savingSettings, setSavingSettings] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [probing, setProbing] = useState(false);
  const [acting, setActing] = useState(false);
  const [feedback, setFeedback] = useState<InlineFeedback | null>(null);

  const [originalModalOpen, setOriginalModalOpen] = useState(false);
  const [originalLoading, setOriginalLoading] = useState(false);
  const [originalUrl, setOriginalUrl] = useState<string | null>(null);
  const [fallbackDownloadUrl, setFallbackDownloadUrl] = useState<string | null>(null);
  const [fallbackDownloadName, setFallbackDownloadName] = useState<string>('clipboard-image.png');

  const originalUrlRef = useRef<string | null>(null);
  const fallbackUrlRef = useRef<string | null>(null);

  const replaceOriginalUrl = useCallback((next: string | null) => {
    if (originalUrlRef.current) {
      URL.revokeObjectURL(originalUrlRef.current);
    }
    originalUrlRef.current = next;
    setOriginalUrl(next);
  }, []);

  const replaceFallbackDownloadUrl = useCallback((next: string | null) => {
    if (fallbackUrlRef.current) {
      URL.revokeObjectURL(fallbackUrlRef.current);
    }
    fallbackUrlRef.current = next;
    setFallbackDownloadUrl(next);
  }, []);

  useEffect(() => {
    return () => {
      if (originalUrlRef.current) {
        URL.revokeObjectURL(originalUrlRef.current);
      }
      if (fallbackUrlRef.current) {
        URL.revokeObjectURL(fallbackUrlRef.current);
      }
    };
  }, []);

  // 250ms client-side debounce over loaded 100 items.
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(searchInput.trim().toLowerCase());
    }, 250);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  const loadAll = useCallback(async (clearFeedback = false) => {
    setLoading(true);
    if (clearFeedback) {
      setFeedback(null);
    }
    try {
      const [nextStatus, nextSettings, nextServers, nextItems] = await Promise.all([
        clipboardAPI.getStatus(),
        clipboardAPI.getSettings(),
        clipboardAPI.listServers(),
        clipboardAPI.listItems({ limit: 100 })
      ]);
      setStatus(nextStatus);
      setSettings(nextSettings);
      setServers(nextServers);
      setItems(nextItems);
      setHasMore(nextItems.length >= 100);
      setSelectedId((prev) => {
        if (prev && nextItems.some((it) => it.id === prev)) {
          return prev;
        }
        return nextItems[0]?.id ?? '';
      });
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '加载剪贴板数据失败')
      });
    } finally {
      setLoading(false);
    }
  }, []);

  const handleLoadMore = useCallback(async () => {
    if (items.length === 0) return;
    const last = items[items.length - 1];
    setLoadingMore(true);
    try {
      const more = await clipboardAPI.listItems({ limit: 100, before: last.lastSeenAtMs });
      let added = 0;
      setItems((prev) => {
        const known = new Set(prev.map((entry) => entry.id));
        const fresh = more.filter((entry) => !known.has(entry.id));
        added = fresh.length;
        return [...prev, ...fresh];
      });
      setHasMore(more.length >= 100 && added > 0);
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '加载更多失败')
      });
    } finally {
      setLoadingMore(false);
    }
  }, [items]);

  const refreshItemsAndStatus = useCallback(async () => {
    try {
      const [nextItems, nextStatus] = await Promise.all([
        clipboardAPI.listItems({ limit: 100 }),
        clipboardAPI.getStatus()
      ]);
      setItems(nextItems);
      setStatus(nextStatus);
      setSelectedId((prev) => {
        if (prev && nextItems.some((it) => it.id === prev)) {
          return prev;
        }
        return nextItems[0]?.id ?? '';
      });
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '刷新列表失败')
      });
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  // Switching the active control-plane server must not keep another server's history.
  useEffect(() => subscribeTransportTargetChange(() => void loadAll(true)), [loadAll]);

  // SSE 实时事件替代轮询（后端 /events 推送 clipboard 变更帧与 ready 帧，自带断线重连与 15s 心跳）：
  // 首帧 ready 不重复拉列表（loadAll 已加载）；重连首帧与后续变更帧 350ms 防抖合并刷新 items + status。
  // SSE 断开时不做定时轮询兜底，仅显示「推送重连中」并依赖聚焦/重新可见同步与手动刷新。
  const [liveStreamState, setLiveStreamState] = useState<'connecting' | 'live' | 'reconnecting'>('connecting');
  useEffect(() => {
    let debounceTimer: number | null = null;
    let firstFrameSeen = false;
    const scheduleRefresh = () => {
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      debounceTimer = window.setTimeout(() => {
        debounceTimer = null;
        if (!document.hidden) void refreshItemsAndStatus();
      }, 350);
    };
    setLiveStreamState('connecting');
    const source = guardedWebUiEventSource('/v1/management/webui/clipboard/events', { silenceTimeoutMs: 45000 });
    source.onopen = () => setLiveStreamState('live');
    source.onmessage = () => {
      setLiveStreamState('live');
      if (!firstFrameSeen) {
        firstFrameSeen = true;
        return;
      }
      scheduleRefresh();
    };
    source.onerror = () => setLiveStreamState('reconnecting');

    const onActive = () => { if (!document.hidden) scheduleRefresh(); };
    document.addEventListener('visibilitychange', onActive);
    window.addEventListener('focus', onActive);
    return () => {
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      source.close();
      document.removeEventListener('visibilitychange', onActive);
      window.removeEventListener('focus', onActive);
    };
  }, [refreshItemsAndStatus]);



  const filteredItems = useMemo(() => {
    return items.filter((item) => {
      if (kindFilter !== 'all' && item.kind !== kindFilter) {
        return false;
      }
      if (!debouncedQuery) {
        return true;
      }
      if (item.preview.toLowerCase().includes(debouncedQuery)) return true;
      if (item.id.toLowerCase().includes(debouncedQuery)) return true;
      if (item.sourceApp && item.sourceApp.toLowerCase().includes(debouncedQuery)) return true;
      if (Array.isArray(item.files)) {
        return item.files.some((f) => f.toLowerCase().includes(debouncedQuery));
      }
      return false;
    });
  }, [items, kindFilter, debouncedQuery]);

  const selectedItem = useMemo(() => {
    if (!filteredItems.length) return null;
    return filteredItems.find((it) => it.id === selectedId) ?? filteredItems[0];
  }, [filteredItems, selectedId]);

  const activeItemId = selectedItem?.id ?? '';

  // Load detail for text/link items when selection changes; clear previous download fallback.
  useEffect(() => {
    replaceFallbackDownloadUrl(null);
    if (!activeItemId) {
      setDetail(null);
      return;
    }
    let cancelled = false;
    setDetailLoading(true);
    clipboardAPI
      .getItem(activeItemId)
      .then((loaded) => {
        if (!cancelled) {
          setDetail(loaded);
        }
      })
      .catch((error) => {
        if (!cancelled) {
          setDetail(null);
          setFeedback({
            tone: 'danger',
            text: extractClipboardErrorMessage(error, '加载条目详情失败')
          });
        }
      })
      .finally(() => {
        if (!cancelled) {
          setDetailLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [activeItemId, replaceFallbackDownloadUrl]);

  const applySettingsPatch = useCallback(async (patch: ClipboardSettingsPatch, successText: string) => {
    setSavingSettings(true);
    setFeedback(null);
    try {
      const updated = await clipboardAPI.patchSettings(patch);
      setSettings(updated);
      const nextStatus = await clipboardAPI.getStatus();
      setStatus(nextStatus);
      setFeedback({ tone: 'secondary', text: successText });
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '保存设置失败')
      });
    } finally {
      setSavingSettings(false);
    }
  }, []);

  const handleTriggerSync = useCallback(async () => {
    setSyncing(true);
    setFeedback(null);
    try {
      await clipboardAPI.triggerSync();
      await refreshItemsAndStatus();
      setFeedback({ tone: 'secondary', text: '同步完成' });
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '手动同步失败')
      });
      try {
        setStatus(await clipboardAPI.getStatus());
      } catch {
        // Keep primary sync error visible.
      }
    } finally {
      setSyncing(false);
    }
  }, [refreshItemsAndStatus]);

  const handleCopyText = useCallback(async (text: string, label = '已复制到剪贴板') => {
    if (!navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
      setFeedback({ tone: 'danger', text: '当前浏览器环境不支持写入剪贴板（需要 HTTPS 或 localhost）' });
      return false;
    }
    await navigator.clipboard.writeText(text);
    setFeedback({ tone: 'secondary', text: label });
    return true;
  }, []);

  const handleDownloadImage = useCallback(async (item: ClipboardEntry) => {
    try {
      const { blob, contentType } = await clipboardAPI.getItemContentBlob(item.id);
      const url = URL.createObjectURL(blob);
      const ext = extensionForMime(contentType || item.mime);
      const a = document.createElement('a');
      a.href = url;
      a.download = `clipboard-${item.id.slice(0, 8)}.${ext}`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
      setFeedback({ tone: 'secondary', text: '已开始下载原图' });
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '下载原图失败')
      });
    }
  }, []);

  const handleCopyItem = useCallback(
    async (item: ClipboardEntry) => {
      setActing(true);
      setFeedback(null);
      try {
        if (item.kind === 'image') {
          const { blob, contentType } = await clipboardAPI.getItemContentBlob(item.id);
          const mime = contentType || item.mime || 'image/png';
          let copied = false;
          const NativeClipboardItem =
            typeof ClipboardItem !== 'undefined' ? ClipboardItem : undefined;
          if (
            NativeClipboardItem &&
            navigator.clipboard &&
            typeof navigator.clipboard.write === 'function'
          ) {
            try {
              await navigator.clipboard.write([new NativeClipboardItem({ [mime]: blob })]);
              copied = true;
            } catch {
              // Many browsers only accept image/png in ClipboardItem; try converting via canvas.
              if (mime !== 'image/png') {
                try {
                  const pngBlob = await blobToPngBlob(blob);
                  await navigator.clipboard.write([new NativeClipboardItem({ 'image/png': pngBlob })]);
                  copied = true;
                } catch {
                  copied = false;
                }
              }
            }
          }
          if (copied) {
            replaceFallbackDownloadUrl(null);
            setFeedback({ tone: 'secondary', text: '图片已复制到剪贴板' });
            await refreshItemsAndStatus();
          } else {
            const url = URL.createObjectURL(blob);
            setFallbackDownloadName(`clipboard-${item.id.slice(0, 8)}.${extensionForMime(mime)}`);
            replaceFallbackDownloadUrl(url);
            setFeedback({
              tone: 'secondary',
              text: '浏览器不支持直接复制此图片，请使用下方「下载原图」链接'
            });
          }
          return;
        }

        if (item.kind === 'file') {
          const joined = (item.files ?? []).join('\n');
          if (!joined) {
            setFeedback({ tone: 'danger', text: '文件路径为空' });
            return;
          }
          const ok = await handleCopyText(joined, '文件路径已复制');
          if (ok) {
            await refreshItemsAndStatus();
          }
          return;
        }

        // Text or link: fetch full exact bytes via /items/{id}/content.
        const fullText = await clipboardAPI.getItemContentText(item.id);
        const ok = await handleCopyText(fullText, '已复制到剪贴板');
        if (ok) {
          await refreshItemsAndStatus();
        }
      } catch (error) {
        setFeedback({
          tone: 'danger',
          text: extractClipboardErrorMessage(error, '复制失败')
        });
      } finally {
        setActing(false);
      }
    },
    [handleCopyText, refreshItemsAndStatus, replaceFallbackDownloadUrl]
  );

  const handleCopySinglePath = useCallback(
    async (filePath: string) => {
      setActing(true);
      setFeedback(null);
      try {
        const ok = await handleCopyText(filePath, '路径已复制');
        if (ok) {
          await refreshItemsAndStatus();
        }
      } catch (error) {
        setFeedback({
          tone: 'danger',
          text: extractClipboardErrorMessage(error, '复制路径失败')
        });
      } finally {
        setActing(false);
      }
    },
    [handleCopyText, refreshItemsAndStatus]
  );

  const handleTogglePin = useCallback(
    async (item: ClipboardEntry) => {
      setActing(true);
      setFeedback(null);
      try {
        const updated = await clipboardAPI.pinItem(item.id, !item.pinned);
        setFeedback({
          tone: 'secondary',
          text: updated.pinned ? '已置顶' : '已取消置顶'
        });
        await refreshItemsAndStatus();
      } catch (error) {
        setFeedback({
          tone: 'danger',
          text: extractClipboardErrorMessage(error, '更新置顶状态失败')
        });
      } finally {
        setActing(false);
      }
    },
    [refreshItemsAndStatus]
  );

  const handleDelete = useCallback(
    async (item: ClipboardEntry) => {
      setActing(true);
      setFeedback(null);
      try {
        await clipboardAPI.deleteItem(item.id);
        setFeedback({ tone: 'secondary', text: '已删除条目' });
        await refreshItemsAndStatus();
      } catch (error) {
        setFeedback({
          tone: 'danger',
          text: extractClipboardErrorMessage(error, '删除条目失败')
        });
      } finally {
        setActing(false);
      }
    },
    [refreshItemsAndStatus]
  );

  const handleOpenOriginalImage = useCallback(
    async (item: ClipboardEntry) => {
      setOriginalModalOpen(true);
      setOriginalLoading(true);
      replaceOriginalUrl(null);
      try {
        const { blob } = await clipboardAPI.getItemContentBlob(item.id);
        replaceOriginalUrl(URL.createObjectURL(blob));
      } catch (error) {
        setOriginalModalOpen(false);
        setFeedback({
          tone: 'danger',
          text: extractClipboardErrorMessage(error, '加载原图失败')
        });
      } finally {
        setOriginalLoading(false);
      }
    },
    [replaceOriginalUrl]
  );

  const handleProbeTransports = useCallback(async () => {
    setProbing(true);
    setFeedback(null);
    try {
      const res = await clipboardAPI.probeTransports();
      setStatus((prev) =>
        prev
          ? {
              ...prev,
              transports: res.transports.length > 0 ? res.transports : prev.transports,
              transfer: res.transfer ?? prev.transfer
            }
          : prev
      );
      setFeedback({ tone: 'secondary', text: '路径探测完成' });
    } catch (error) {
      setFeedback({
        tone: 'danger',
        text: extractClipboardErrorMessage(error, '路径探测失败')
      });
    } finally {
      setProbing(false);
    }
  }, []);

  const handleMaterializeItem = useCallback(
    async (item: ClipboardEntry) => {
      setActing(true);
      setFeedback(null);
      try {
        const res = await clipboardAPI.materialize(item.id);
        await clipboardAPI.triggerSync().catch(() => undefined);
        await refreshItemsAndStatus();
        setFeedback({
          tone: 'secondary',
          text: res.state === 'ready'
            ? '远端文件已拉取到本地'
            : '已通过 Lumen 多路通道发起拉取，可在上方传输面板查看实时速率'
        });
      } catch (error) {
        setFeedback({
          tone: 'danger',
          text: extractClipboardErrorMessage(error, '发起拉取失败')
        });
      } finally {
        setActing(false);
      }
    },
    [refreshItemsAndStatus]
  );

  const handleCopyKeyFingerprint = useCallback(async () => {
    const fp = status?.keyFingerprint?.trim();
    if (!fp) return;
    try {
      await navigator.clipboard.writeText(fp);
      setFeedback({ tone: 'secondary', text: `已复制密钥指纹 ${fp}` });
    } catch {
      setFeedback({ tone: 'danger', text: '复制密钥指纹失败' });
    }
  }, [status?.keyFingerprint]);

  const handleCloseOriginalModal = useCallback(() => {
    setOriginalModalOpen(false);
    replaceOriginalUrl(null);
  }, [replaceOriginalUrl]);

  const serverOptions = useMemo(() => {
    const opts: Array<{ label: string; value: string }> = [{ label: '不同步', value: '' }];
    for (const s of servers) {
      opts.push({
        label: s.label && s.label !== s.endpoint ? `${s.label} (${s.endpoint})` : s.endpoint,
        value: s.id
      });
    }
    const currentTarget = settings?.syncTargetProfileId ?? '';
    if (currentTarget && !servers.some((s) => s.id === currentTarget)) {
      opts.push({ label: currentTarget, value: currentTarget });
    }
    return opts;
  }, [servers, settings?.syncTargetProfileId]);

  const captureUnsupported = status !== null && !status.capture.supported;
  const devices = status?.devices ?? [];
  const deviceTooltip =
    devices.length > 0
      ? devices.map((d) => `${d.name} (${d.platform})`).join(' / ')
      : '暂无已登记设备';

  const nowMs = Date.now();
  const displayText = detail?.id === selectedItem?.id ? detail?.text ?? '' : '';
  const safeLinkHref =
    selectedItem?.kind === 'link'
      ? isSafeHttpUrl(displayText || selectedItem.preview)
      : null;

  // Keyboard navigation mirrors the desktop panel: / search, arrows, Enter copy,
  // P pin, R refresh. Never steal keys while an input or IME composition is active.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.isComposing || originalModalOpen) return;
      const target = event.target as HTMLElement | null;
      const tag = target?.tagName?.toLowerCase() ?? '';
      const editing = tag === 'input' || tag === 'textarea' || tag === 'select' || Boolean(target?.isContentEditable);
      // Buttons, links, switches and open popovers own Enter/Space; only arrows are
      // shared so keyboard navigation still works after clicking a row.
      const interactive = Boolean(
        target?.closest(
          'button, a, [role="switch"], [role="tab"], [role="button"], .ant-modal, .ant-popover'
        )
      );
      if (event.key === '/' && !editing && !interactive && !event.metaKey && !event.ctrlKey && !event.altKey) {
        event.preventDefault();
        searchRef.current?.focus();
        return;
      }
      if (event.key === 'Escape' && editing) {
        target?.blur();
        return;
      }
      if (editing || event.metaKey || event.ctrlKey || event.altKey) return;
      if (interactive && event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
      if (event.key.toLowerCase() === 'r') {
        event.preventDefault();
        void loadAll();
        return;
      }
      if (filteredItems.length === 0) return;
      const current = Math.max(0, filteredItems.findIndex((entry) => entry.id === selectedItem?.id));
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault();
        const delta = event.key === 'ArrowDown' ? 1 : -1;
        const next = Math.max(0, Math.min(filteredItems.length - 1, current + delta));
        setSelectedId(filteredItems[next].id);
        return;
      }
      if (!selectedItem) return;
      if (event.key === 'Enter') {
        event.preventDefault();
        void handleCopyItem(selectedItem);
      } else if (event.key.toLowerCase() === 'p') {
        event.preventDefault();
        void handleTogglePin(selectedItem);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [filteredItems, selectedItem, handleCopyItem, handleTogglePin, loadAll, originalModalOpen]);

  const activity = useMemo(() => {
    const buckets = new Array(24).fill(0);
    const now = Date.now();
    for (const item of items) {
      const age = now - item.lastSeenAtMs;
      if (age >= 0 && age < 24 * 3600 * 1000) {
        const index = 23 - Math.floor(age / 3600000);
        buckets[index] += 1;
      }
    }
    return buckets;
  }, [items]);
  const activityMax = Math.max(1, ...activity);

  const captureOn = Boolean(status?.capture.running);

  const captureLabel = status && !status.capture.supported
    ? '采集不可用'
    : captureOn
      ? '采集运行中'
      : '采集已停止';

  const rawSyncError = String(status?.sync.lastError || '').trim();
  const hasSyncError = Boolean(rawSyncError);
  const hasChineseSyncError = /[\u4e00-\u9fff]/.test(rawSyncError);
  const syncErrorSummary = !rawSyncError
    ? ''
    : rawSyncError === 'clipboard_sync_failed'
      ? '与目标 Server 同步失败，请检查网络或通道状态'
      : hasChineseSyncError
        ? rawSyncError
        : '同步未完成，请检查网络或通道状态';
  const copySyncDiag = () => {
    const lines = [
      `错误码: ${rawSyncError || 'unknown'}`,
      `目标 Server: ${settings?.syncTargetProfileId || '未选择'}`,
      status?.sync.lastSyncAtMs ? `上次同步: ${formatRelativeTimeZh(status.sync.lastSyncAtMs, nowMs)}` : '',
    ].filter(Boolean);
    void writeClipboardText(lines.join('\n')).then(
      () => setFeedback({ tone: 'secondary', text: '已复制同步诊断信息' }),
      () => setFeedback({ tone: 'danger', text: '复制诊断信息失败' }),
    );
  };

  return (
    <PageScaffold
      ghost
      code="LUMEN"
      title="剪贴板 Lumen"
      subTitle={status ? `${status.platform} · ${status.deviceName} · 端到端加密剪贴板矩阵` : '正在连接本机 Server…'}
      extra={(
        <Space size={8} wrap>
          <SettingStatusTag
            status={captureOn ? 'applied' : status && !status.capture.supported ? 'error' : 'unset'}
            label={captureLabel}
            compact
            live={captureOn ? 'polite' : 'off'}
          />
          <SettingStatusTag
            status={liveStreamState === 'live' ? 'applied' : 'saving'}
            label={liveStreamState === 'live' ? '实时推送' : '推送重连中'}
            compact
            live="off"
          />
          <Button
            icon={<ReloadOutlined />}
            loading={loading}
            aria-label="刷新剪贴板"
            onClick={() => void loadAll(true)}
          >
            刷新
          </Button>
        </Space>
      )}
    >
      <div className={styles.workspace}>
      <section className={`${styles.hero} hud-panel`} aria-label="剪贴板概览">
        <span className={styles.heroGlow} aria-hidden />
        <div className={styles.heroMain}>
          <div className={styles.heroStats}>
            <span className={styles.statChip}>
              <span className={styles.statValue}><AnimatedValue>{status?.itemCount ?? items.length}</AnimatedValue></span>
              <span>记录</span>
            </span>
            <span className={styles.statChip}>
              <span className={styles.statValue}><AnimatedValue>{status?.pinnedCount ?? 0}</AnimatedValue></span>
              <span>置顶</span>
            </span>
            <Tooltip title={deviceTooltip}>
              <span className={styles.statChip}>
                <span className={styles.statValue}><AnimatedValue>{devices.length}</AnimatedValue></span>
                <span>设备</span>
              </span>
            </Tooltip>
          </div>
          <div className={styles.activityRow} aria-label="过去 24 小时采集量">
            <span className={styles.eyebrow}>24H ACTIVITY</span>
            <div className={styles.activity}>
              {activity.map((count, index) => (
                <b
                  key={index}
                  title={`${23 - index} 小时前：${count} 条`}
                  style={{ height: `${Math.max(8, Math.round((count / activityMax) * 100))}%` }}
                />
              ))}
            </div>
          </div>
        </div>

        <div className={styles.heroControls}>
          <span className={styles.controlCluster}>
            <span className={styles.controlLabel}>本机采集</span>
            <Switch
              size="small"
              checked={Boolean(settings?.captureEnabled)}
              disabled={savingSettings || captureUnsupported || !settings}
              onChange={(checked) =>
                void applySettingsPatch(
                  { captureEnabled: checked },
                  checked ? '已开启本机采集' : '已关闭本机采集'
                )
              }
            />
          </span>

          <span className={styles.controlCluster}>
            <span className={styles.controlLabel}>加密同步</span>
            <Switch
              size="small"
              checked={Boolean(settings?.syncEnabled)}
              disabled={savingSettings || !settings}
              onChange={(checked) =>
                void applySettingsPatch(
                  { syncEnabled: checked },
                  checked ? '已开启同步' : '已关闭同步'
                )
              }
            />
          </span>

          <span className={styles.controlCluster}>
            <span className={styles.controlLabel}>目标 Server</span>
            <Select
              size="small"
              className={styles.targetSelect}
              value={settings?.syncTargetProfileId ?? ''}
              disabled={savingSettings || !settings}
              options={serverOptions}
              onChange={(value: string) =>
                void applySettingsPatch(
                  { syncTargetProfileId: value },
                  value ? '已更新同步目标' : '已清除同步目标'
                )
              }
            />
            <Button
              size="small"
              className={hasSyncError ? styles.syncRetryBtn : undefined}
              icon={hasSyncError ? <ReloadOutlined spin={syncing} /> : <SyncOutlined spin={syncing} />}
              loading={syncing}
              disabled={!settings?.syncEnabled || !settings?.syncTargetProfileId}
              onClick={() => void handleTriggerSync()}
            >
              {hasSyncError ? '重试同步' : '立即同步'}
            </Button>
          </span>

          <span className={styles.keyCluster}>
            <span className={styles.keyLabel}>KEY FP</span>
            <code className={styles.fingerprint}>{status?.keyFingerprint || '未生成'}</code>
            {status?.keyFingerprint ? (
              <Tooltip title="复制端到端加密密钥指纹">
                <Button
                  size="small"
                  type="text"
                  icon={<CopyOutlined />}
                  aria-label="复制密钥指纹"
                  onClick={() => void handleCopyKeyFingerprint()}
                />
              </Tooltip>
            ) : null}
          </span>

          {captureUnsupported && (
            <span className={styles.controlHint}>
              {status?.capture.reason || '当前主机不支持桌面采集'}
            </span>
          )}
          {status?.sync.lastSyncAtMs ? (
            <span className={styles.controlHint}>
              上次同步 {formatRelativeTimeZh(status.sync.lastSyncAtMs, nowMs)}
            </span>
          ) : null}
          {feedback && (
            <span
              className={
                feedback.tone === 'danger' ? styles.feedbackDanger : styles.feedback
              }
            >
              {feedback.text}
            </span>
          )}
          {hasSyncError && (
            <span className={styles.syncStatusPill} role="alert">
              <span className={styles.syncStatusDot} aria-hidden="true" />
              <span className={styles.syncStatusTag}>同步异常</span>
              <span className={styles.syncStatusSummary}>{syncErrorSummary}</span>
              <Popover
                trigger="click"
                placement="bottomRight"
                content={
                  <div className={styles.syncDiagPopover}>
                    <div className={styles.syncDiagRow}>
                      <span className={styles.syncDiagLabel}>错误码</span>
                      <code className={styles.syncDiagCode}>{rawSyncError}</code>
                    </div>
                    <div className={styles.syncDiagRow}>
                      <span className={styles.syncDiagLabel}>目标 Server</span>
                      <span>{settings?.syncTargetProfileId || '未选择'}</span>
                    </div>
                    {status?.sync.lastSyncAtMs ? (
                      <div className={styles.syncDiagRow}>
                        <span className={styles.syncDiagLabel}>上次同步</span>
                        <span>{formatRelativeTimeZh(status.sync.lastSyncAtMs, nowMs)}</span>
                      </div>
                    ) : null}
                    <Button size="small" icon={<CopyOutlined />} onClick={copySyncDiag}>
                      复制诊断信息
                    </Button>
                  </div>
                }
              >
                <button type="button" className={styles.syncDiagBtn} aria-label="查看同步诊断信息">
                  诊断
                </button>
              </Popover>
            </span>
          )}
        </div>

        <ClipboardTransportPanel
          status={status}
          settings={settings}
          servers={servers}
          savingSettings={savingSettings}
          probing={probing}
          onPatchSettings={applySettingsPatch}
          onProbe={handleProbeTransports}
        />
      </section>

      <div className={styles.bodyGrid}>
        <section className={`${styles.listPanel} hud-panel`} aria-label="剪贴板历史列表">
          <div className={styles.listToolbar}>
            <Input
              ref={searchRef as never}
              className={styles.searchInput}
              allowClear
              prefix={<SearchOutlined />}
              placeholder="搜索预览、路径或 ID…"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
            />
            <div className={styles.filterRow} role="tablist" aria-label="按类型筛选">
              {KIND_OPTIONS.map((option) => {
                const count =
                  option.value === 'all'
                    ? items.length
                    : items.filter((item) => item.kind === option.value).length;
                const active = kindFilter === option.value;
                return (
                  <button
                    key={option.value}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    className={`${styles.filterChip} ${
                      active ? styles.filterChipActive : ''
                    }`}
                    onClick={() => setKindFilter(option.value)}
                  >
                    {option.label}
                    <span className={styles.filterCount}>{count}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className={styles.listScroll}>
            {loading && items.length === 0 ? (
              <div style={{ padding: '8px 6px' }}>
                <HudSkeleton variant="list" count={8} compact label="正在读取剪贴板" />
              </div>
            ) : filteredItems.length === 0 ? (
              <HudStateView
                compact
                code={items.length === 0 ? 'NO_CLIPS' : 'NO_MATCH'}
                title={items.length === 0 ? '还没有剪贴板记录' : '没有匹配的条目'}
                description={items.length === 0
                  ? '打开本机采集后复制文本、图片或文件，记录会实时出现在这里。'
                  : '换一个关键词，或切换上方类型筛选。'}
              />
            ) : (
              filteredItems.map((item) => {
                const isSelected = selectedItem?.id === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    aria-pressed={isSelected}
                    className={`${styles.listRow} ${
                      isSelected ? styles.listRowSelected : ''
                    }`}
                    onClick={() => setSelectedId(item.id)}
                  >
                    <span className={styles.rowGlyph} data-kind={item.kind} aria-hidden>
                      {item.kind === 'image' && item.thumbnailDataUrl ? (
                        <img
                          className={styles.rowGlyphImage}
                          src={item.thumbnailDataUrl}
                          alt=""
                        />
                      ) : (
                        renderKindIcon(item.kind)
                      )}
                    </span>
                    <span className={styles.rowMain}>
                      <span className={styles.rowTitle} title={item.preview}>
                        {item.preview || `(${KIND_LABELS[item.kind]})`}
                      </span>
                      <span className={styles.rowMeta}>
                        <span className={styles.rowKind}>{KIND_LABELS[item.kind]}</span>
                        <span>{formatByteSize(item.byteSize)}</span>
                        <span>{formatRelativeTimeZh(item.lastSeenAtMs, nowMs)}</span>
                      </span>
                    </span>
                    {item.pinned && (
                      <StarFilled className={styles.rowPin} aria-label="已置顶" />
                    )}
                  </button>
                );
              })
            )}
          </div>

          <div className={styles.listFooter}>
            <span>
              显示 {filteredItems.length} / {items.length}
            </span>
            {hasMore ? (
              <Button size="small" type="link" loading={loadingMore} onClick={() => void handleLoadMore()}>
                加载更多
              </Button>
            ) : null}
            <span>
              {status && !status.capture.supported
                ? '采集不可用'
                : captureOn
                  ? '实时采集中'
                  : '采集已暂停'}
              {' · '}/ 搜索 · P 置顶
            </span>
          </div>
        </section>

        <section className={`${styles.previewPanel} hud-panel`} aria-label="剪贴板内容预览">
          {!selectedItem ? (
            <HudStateView
              compact
              code="PREVIEW // IDLE"
              title="选择一条记录"
              description="右侧会展示完整文本、图片或文件路径，并提供复制、置顶与删除操作。"
            />
          ) : (
            <div key={selectedItem.id} className={`${styles.previewInner} aih-fade-in`}>
              <div className={styles.previewHead}>
                <div className={styles.previewIdentity}>
                  <span className={styles.kindBadge} data-kind={selectedItem.kind}>
                    {renderKindIcon(selectedItem.kind)}
                    <span>{KIND_LABELS[selectedItem.kind]}</span>
                  </span>
                  <span className={styles.previewMeta}>
                    {formatByteSize(selectedItem.byteSize)}
                    {' · '}
                    {formatRelativeTimeZh(selectedItem.lastSeenAtMs, nowMs)}
                    {' · '}
                    采集 {selectedItem.seenCount} 次
                    {selectedItem.kind === 'image' &&
                    selectedItem.width &&
                    selectedItem.height
                      ? ` · ${selectedItem.width}×${selectedItem.height}`
                      : ''}
                    {selectedItem.sourceApp ? ` · 来源 ${selectedItem.sourceApp}` : ''}
                  </span>
                </div>

                <div className={styles.previewActions}>
                  <Button
                    size="small"
                    type="primary"
                    icon={<CopyOutlined />}
                    loading={acting}
                    onClick={() => void handleCopyItem(selectedItem)}
                  >
                    复制
                  </Button>
                  <Tooltip title={selectedItem.pinned ? '取消置顶' : '置顶'}>
                    <Button
                      size="small"
                      icon={selectedItem.pinned ? <PushpinFilled /> : <PushpinOutlined />}
                      loading={acting}
                      aria-label={selectedItem.pinned ? '取消置顶' : '置顶'}
                      onClick={() => void handleTogglePin(selectedItem)}
                    />
                  </Tooltip>
                  <Popconfirm
                    title="确认删除这条剪贴板记录？"
                    okText="删除"
                    cancelText="取消"
                    okButtonProps={{ danger: true }}
                    onConfirm={() => void handleDelete(selectedItem)}
                  >
                    <Button
                      size="small"
                      danger
                      icon={<DeleteOutlined />}
                      disabled={acting}
                      aria-label="删除"
                    />
                  </Popconfirm>
                </div>
              </div>

              <div className={styles.previewBody}>
                <div className={styles.contentSurface} data-kind={selectedItem.kind}>
                  {selectedItem.kind === 'image' ? (
                    <div className={styles.imagePreviewBox}>
                      {selectedItem.thumbnailDataUrl ? (
                        <div className={styles.thumbnailFrame}>
                          <img
                            src={selectedItem.thumbnailDataUrl}
                            alt={selectedItem.preview || '剪贴板图片缩略图'}
                            className={styles.thumbnailImg}
                          />
                        </div>
                      ) : (
                        <div className={styles.thumbnailPlaceholder}>
                          <PictureOutlined style={{ fontSize: 24 }} />
                          <span>暂无缩略图</span>
                        </div>
                      )}
                      <div className={styles.imageActionsRow}>
                        <Button
                          size="small"
                          icon={<EyeOutlined />}
                          onClick={() => void handleOpenOriginalImage(selectedItem)}
                        >
                          查看原图
                        </Button>
                        <Button
                          size="small"
                          icon={<DownloadOutlined />}
                          onClick={() => void handleDownloadImage(selectedItem)}
                        >
                          下载原图
                        </Button>
                        {fallbackDownloadUrl && (
                          <a
                            href={fallbackDownloadUrl}
                            download={fallbackDownloadName}
                            rel="noopener noreferrer"
                          >
                            直接下载 ({fallbackDownloadName})
                          </a>
                        )}
                      </div>
                    </div>
                  ) : selectedItem.kind === 'file' ? (
                    <div className={styles.fileList}>
                      {selectedItem.materialized === false && (
                        <div className={styles.fileRow}>
                          <span className={styles.filePath}>
                            远端文件（来源设备路径，尚未拉取到本地）
                          </span>
                          <Button
                            size="small"
                            type="primary"
                            icon={<DownloadOutlined />}
                            loading={acting}
                            onClick={() => void handleMaterializeItem(selectedItem)}
                          >
                            通过 Lumen 拉取到本地
                          </Button>
                        </div>
                      )}
                      {selectedItem.files && selectedItem.files.length > 0 ? (
                        selectedItem.files.map((filePath) => (
                          <div key={filePath} className={styles.fileRow}>
                            <span className={styles.filePath}>{filePath}</span>
                            <Button
                              size="small"
                              icon={<CopyOutlined />}
                              disabled={acting}
                              onClick={() => void handleCopySinglePath(filePath)}
                            >
                              复制路径
                            </Button>
                          </div>
                        ))
                      ) : (
                        <span className={styles.truncationNote}>该条目没有文件路径记录</span>
                      )}
                    </div>
                  ) : (
                    <>
                      {safeLinkHref && (
                        <div className={styles.linkRow}>
                          <LinkOutlined />
                          <a href={safeLinkHref} target="_blank" rel="noopener noreferrer">
                            {safeLinkHref}
                          </a>
                        </div>
                      )}
                      {detailLoading ? (
                        <div className={styles.listLoading}>
                          <Spin size="small" />
                        </div>
                      ) : (
                        <>
                          <pre className={styles.textPreview}>
                            {displayText || selectedItem.preview}
                          </pre>
                          {detail?.id === selectedItem.id && detail.textTruncated && (
                            <span className={styles.truncationNote}>
                              预览已截断至前 64 KiB；点击「复制」会拉取并复制完整原文。
                            </span>
                          )}
                        </>
                      )}
                    </>
                  )}
                </div>
              </div>
            </div>
          )}
        </section>
      </div>

      <Modal
        open={originalModalOpen}
        title={selectedItem?.preview || '原图预览'}
        footer={null}
        width={820}
        onCancel={handleCloseOriginalModal}
        destroyOnClose
      >
        <div className={styles.modalImageWrap}>
          {originalLoading || !originalUrl ? (
            <Spin />
          ) : (
            <img src={originalUrl} alt="原图" className={styles.modalImage} />
          )}
        </div>
      </Modal>
      </div>
    </PageScaffold>
  );
}
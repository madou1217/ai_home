import { useEffect, useRef, type RefObject } from 'react';
import { localFilePath } from './markdown-clipboard-path';
import { markdownAttachment, markdownFileLinks } from './markdown-insert';

export type CaptureInsertion = (start?: number, end?: number, focusImage?: boolean) => (text: string) => void;
interface TransferOptions {
  region: RefObject<HTMLElement>;
  capture: CaptureInsertion;
  sourceAt: (x: number, y: number) => number | undefined;
  openHistory: () => void;
  notePath: (raw: string) => void;
  report: (message: string) => void;
}

function targetRegion(target: EventTarget | null) {
  return target instanceof Element && !target.closest('dialog') && target.closest('[data-md-workspace]');
}
function previewOffset(target: Element, x: number, y: number) {
  const browser = document as Document & {
    caretPositionFromPoint?: (x: number, y: number) => {offsetNode: Node; offset: number} | null;
    caretRangeFromPoint?: (x: number, y: number) => Range | null;
  };
  const position = browser.caretPositionFromPoint?.(x, y);
  const range = position ? undefined : browser.caretRangeFromPoint?.(x, y);
  const node = position?.offsetNode || range?.startContainer;
  const owner = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>('[data-source-start]');
  if (owner && node && targetRegion(owner)) {
    if (owner.hasAttribute('data-md-atom')) return Number(owner.dataset.sourceStart);
    const before = document.createRange();
    before.selectNodeContents(owner);
    before.setEnd(node, position?.offset ?? range?.startOffset ?? 0);
    return Number(owner.dataset.sourceStart) + before.toString().length;
  }
  const field = target.closest<HTMLElement>('[data-source-start]');
  return field ? Number(field.dataset.sourceStart) : undefined;
}

async function readClipboardImages(): Promise<File[]> {
  const items = await navigator.clipboard.read();
  const images = await Promise.all(items.map(async item => {
    const mime = item.types.find(type => type.startsWith('image/'));
    if (!mime) return;
    const blob = await item.getType(mime);
    return new File([blob], 'image.' + mime.slice(6), { type: mime });
  }));
  return images.filter((file): file is File => file !== undefined);
}

export default function useMarkdownTransfers(options: TransferOptions) {
  const latest = useRef(options);
  latest.current = options;
  useEffect(() => {
    const region = options.region.current;
    if (!region) return;
    const controller = new AbortController();
    const key = (event: KeyboardEvent) => {
      if (event.defaultPrevented || document.querySelector('dialog[open]') || event.altKey ||
          !(event.metaKey || event.ctrlKey) || !event.shiftKey || event.key.toLowerCase() !== 'v') return;
      if (!region.contains(event.target as Node) && event.target !== document.body) return;
      if ((event.target as Element).closest?.('input,textarea,select') && !targetRegion(event.target)) return;
      event.preventDefault(); event.stopPropagation(); latest.current.openHistory();
    };
    const transfer = (event: ClipboardEvent | DragEvent) => {
      if (!targetRegion(event.target)) return;
      const drop = event.type === 'drop';
      const data = drop ? (event as DragEvent).dataTransfer : (event as ClipboardEvent).clipboardData;
      if (!data) return;
      const files = data.files.length ? Array.from(data.files) : Array.from(data.items || []).flatMap(item => {
        const file = item.kind === 'file' ? item.getAsFile() : null;
        return file ? [file] : [];
      });
      const raw = data.getData('text/uri-list') || data.getData('text/plain');
      // Local files arrive via text/uri-list on some desktops and plain paths on others.
      const lines = raw.length <= 65536 ? raw.trim().split(/\r?\n/).filter(line => line && !line.startsWith('#')) : [];
      const paths = lines.map(localFilePath);
      // WebKitGTK may expose a native PNG only via the async clipboard API during
      // the trusted paste gesture. Capture the original insertion range before awaiting it.
      const readSystemImage = !drop && event.isTrusted && !files.length && !data.types.length && !raw
        && navigator.platform.startsWith('Linux') && typeof navigator.clipboard?.read === 'function';
      if (!readSystemImage && !files.length && (!paths.length || paths.some(path => !path))) return;
      event.preventDefault(); event.stopPropagation();
      const api = latest.current;
      const point = event as DragEvent;
      const offset = drop ? api.sourceAt(point.clientX, point.clientY) ??
        previewOffset(event.target as Element, point.clientX, point.clientY) : undefined;
      const pastedIntoProse = event.target instanceof Element && !!event.target.closest('[data-md-prose]');
      const insert = api.capture(offset, offset, pastedIntoProse && (readSystemImage || files.some(file => file.type.startsWith('image/'))));
      if (!readSystemImage && !files.length) {
        if (paths.length === 1) api.notePath(paths[0]!);
        insert(markdownFileLinks(paths as string[]));
        return;
      }
      const attachments = readSystemImage ? readClipboardImages() : Promise.resolve(files);
      void attachments.then(items => Promise.all(items.map(file => markdownAttachment(file, file.name, controller.signal))))
        .then(parts => { if (parts.length && !controller.signal.aborted) insert(parts.join('\n\n')); })
        .catch(error => { if (!controller.signal.aborted) api.report(error instanceof Error ? error.message : '附件读取失败'); });
    };
    const dragOver = (event: DragEvent) => {
      if (targetRegion(event.target) && (event.dataTransfer?.types.includes('Files') || event.dataTransfer?.types.includes('text/uri-list'))) {
        event.preventDefault();
        if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy';
      }
    };
    window.addEventListener('keydown', key, true);
    region.addEventListener('paste', transfer, true);
    region.addEventListener('drop', transfer, true);
    region.addEventListener('dragover', dragOver, true);
    return () => {
      controller.abort();
      window.removeEventListener('keydown', key, true);
      region.removeEventListener('paste', transfer, true);
      region.removeEventListener('drop', transfer, true);
      region.removeEventListener('dragover', dragOver, true);
    };
  }, [options.region]);
}

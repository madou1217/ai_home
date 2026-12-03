export interface DesktopMarkdownDocument {
  id: string;
  name: string;
  path: string;
  dirty?: boolean;
  content: string;
}

interface NativeRuntime {
  core: { invoke<T>(command: string, args?: Record<string, unknown>): Promise<T> };
  event: { listen(event: string, callback: () => void): Promise<() => void> };
}

const native = typeof window === 'undefined' ? undefined :
  (window as Window & { __TAURI__?: NativeRuntime }).__TAURI__;

// Markdown URLs percent-encode non-ASCII filenames and spaces. Rust validates
// the decoded relative path against the current document's directory.
function imagePath(url: string) {
  const path = url.split(/[?#]/, 1)[0];
  try {
    return decodeURIComponent(path);
  } catch {
    return path;
  }
}

function createBridge(runtime: NativeRuntime) {
  const { invoke } = runtime.core;
  return {
    open: (pathHint?: string) => invoke<DesktopMarkdownDocument | null>('open_markdown', { pathHint }),
    save: (id: string, content: string) => invoke<DesktopMarkdownDocument>('save_markdown', { id, content }),
    saveAs: (name: string, content: string) =>
      invoke<DesktopMarkdownDocument | null>('save_markdown_as', { name, content }),
    image: (id: string, relativePath: string) => invoke<string>('markdown_image', { id, relativePath: imagePath(relativePath) }),
    newWindow: (draft?: { name: string; content: string; id?: string; dirty?: boolean }) => invoke<void>('new_markdown_window', { draft }),
    toggleFullscreen: () => invoke<boolean>('toggle_markdown_fullscreen'),
    setDirty: (dirty: boolean) => invoke<void>('markdown_dirty', { dirty }),
    async onOpen(receive: (doc: DesktopMarkdownDocument) => void, onError?: (message: string) => void) {
      const consume = async () => {
        try {
          const doc = await invoke<DesktopMarkdownDocument | null>('take_markdown');
          if (doc) receive(doc);
        } catch (error) {
          onError?.(String(error));
        }
      };
      const stop = await runtime.event.listen('markdown-open', consume);
      await consume();
      return stop;
    },
  };
}

export const desktopMarkdown = native ? createBridge(native) : undefined;

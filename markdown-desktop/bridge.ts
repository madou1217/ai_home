export interface DesktopMarkdownDocument {
  id: string;
  name: string;
  path: string;
  createdAt?: number;
  modifiedAt?: number;
  dirty?: boolean;
  linkedPath?: string;
  libraryKey?: string;
  content: string;
}

export type MarkdownFileCommand = 'new' | 'open' | 'path' | 'save' | 'save-as' | 'new-window';

interface NativeRuntime {
  core: { invoke<T>(command: string, args?: Record<string, unknown> | Uint8Array, options?: { headers: Record<string, string> }): Promise<T> };
  event: { listen<T>(event: string, callback: (event: { payload: T }) => void): Promise<() => void> };
  window: { getCurrentWindow(): {
    isFullscreen(): Promise<boolean>;
    onResized(callback: () => void): Promise<() => void>;
  } };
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
    clipboardPath: (interactive = false) => invoke<string | null>('current_markdown_path', { interactive }),
    printDocument: () => invoke<void>('print_markdown'),
    exportDocument: (name: string, extension: string, bytes: Uint8Array) =>
      invoke<boolean>('export_document', bytes, { headers: {
        'x-md-format': extension, 'x-md-name': btoa(String.fromCharCode(...new TextEncoder().encode(name))),
      } }),
    open: (pathHint?: string) => invoke<DesktopMarkdownDocument | null>('open_markdown', { pathHint }),
    save: (id: string, content: string) => invoke<DesktopMarkdownDocument>('save_markdown', { id, content }),
    reopenSaved: (path: string) => invoke<DesktopMarkdownDocument>('reopen_library_file', { path }),
    saveAs: (name: string, content: string, mode: 'copy' | 'link' = 'copy', id?: string) =>
      invoke<DesktopMarkdownDocument | null>('save_markdown_as', { name, content, mode, id }),
    image: (id: string, relativePath: string) => invoke<string>('markdown_image', { id, relativePath: imagePath(relativePath) }),
    asset: (id: string, relativePath: string) => invoke<{ mime: string; base64: string }>('markdown_asset', { id, relativePath: imagePath(relativePath) }),
    newTaskWindow: (id: string, workspace: string) => invoke<void>('new_markdown_window', { task: { task: id, workspace } }),
    newWindow: (draft?: { name: string; content: string; id?: string; dirty?: boolean; libraryKey?: string }) => invoke<void>('new_markdown_window', { draft }),
    toggleFullscreen: () => invoke<boolean>('toggle_markdown_fullscreen'),
    async onFullscreenChange(receive: (fullscreen: boolean) => void) {
      const current = runtime.window.getCurrentWindow();
      const sync = () => { void current.isFullscreen().then(receive).catch(() => {}); };
      const stop = await current.onResized(sync);
      sync();
      return stop;
    },
    setDirty: (dirty: boolean, title?: string) => invoke<void>('markdown_dirty', { dirty, title }),
    onFileCommand: (receive: (command: MarkdownFileCommand) => void) =>
      runtime.event.listen<MarkdownFileCommand>('markdown-file-command', ({ payload }) => receive(payload)),
    async onOpen(receive: (doc: DesktopMarkdownDocument) => void, onError?: (message: string) => void, onTask?: (id: string, workspace: string) => void) {
      const consume = async () => {
        try {
          const doc = await invoke<DesktopMarkdownDocument | { task: string; workspace: string } | null>('take_markdown');
          if (doc && 'task' in doc) onTask?.(doc.task, doc.workspace);
          else if (doc) receive(doc);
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

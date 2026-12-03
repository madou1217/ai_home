// A filename copied by Finder/Explorer and a text/uri-list entry both name the
// current item. Never look up clipboard history to infer what the user copied.
export function localFilePath(value: string): string | undefined {
  let text = value.trim();
  if (!text || text.length > 32768 || /[\u0000-\u001f]/.test(text)) return;
  if ((text[0] === '"' || text[0] === "'") && text.at(-1) === text[0]) text = text.slice(1, -1);
  if (/^file:\/\//i.test(text)) {
    try {
      const uri = new URL(text);
      if (uri.search || uri.hash || uri.username || uri.password || uri.port) return;
      const path = decodeURIComponent(uri.pathname);
      if (/[\u0000-\u001f]/.test(path)) return;
      if (uri.hostname && uri.hostname !== 'localhost') return '\\\\' + uri.hostname + path.replace(/\//g, '\\');
      if (/^\/[a-z]:\//i.test(path)) return path.slice(1).replace(/\//g, '\\');
      return path;
    } catch { return; }
  }
  if (/^(?:[a-z]:[\\/]|\\\\[^\\/]+[\\/][^\\/]+)/i.test(text)) return text;
  if (text.startsWith('/')) return text.replace(/\\ /g, ' ');
}

export function markdownClipboardPath(value: string): string | undefined {
  const path = localFilePath(value);
  return path && /\.(md|mdown|markdown|mkd)$/i.test(path) ? path : undefined;
}

export async function browserClipboardPath(interactive = false): Promise<string | null> {
  if (!navigator.clipboard?.readText) return null;
  if (!interactive) {
    try {
      const permission = await navigator.permissions.query({ name: 'clipboard-read' as PermissionName });
      if (permission.state !== 'granted' || !document.hasFocus()) return null;
    } catch { return null; }
  }
  return markdownClipboardPath(await navigator.clipboard.readText()) || null;
}

// App references contain a catalog identifier, never a shell command or target URL.
export function applicationId(href: string): string | undefined {
  const match = /^app:\/\/\/?([^\s?#/]+)$/.exec(href);
  if (!match) return;
  try {
    const id = decodeURIComponent(match[1]);
    if (id && id.length <= 2048 && !/[\u0000-\u001f]/.test(id)) return id;
  } catch { /* A malformed escape has no corresponding catalog entry. */ }
}

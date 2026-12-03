const rasterImage = /^image\/(?:png|jpeg|gif|webp|avif|bmp|x-icon)$/i;

function label(value: string) {
  return value.replace(/[\r\n]+/g, ' ').replace(/[\\[\]_*`<>]/g, '\\$&');
}

function encodeSegment(segment: string): string {
  return encodeURIComponent(segment).replace(/[()]/g, (char) => char === '(' ? '%28' : '%29');
}

export function markdownFileLinks(paths: readonly string[]): string {
  return paths.map((path) => {
    const normalized = /^(?:[A-Za-z]:[\\/]|\\\\)/.test(path) ? path.replace(/\\/g, '/') : path;
    if (/^(?:file|https?):\/\//i.test(normalized)) {
      const url = new URL(normalized);
      let name = url.pathname.split('/').filter(Boolean).pop() || url.hostname || path;
      try { name = decodeURIComponent(name); } catch { /* A literal percent is legal in a path. */ }
      const href = url.href.replace(/[()]/g, (char) => char === '(' ? '%28' : '%29');
      return '[' + label(name) + '](' + href + ')';
    }
    const filename = normalized.split('/').filter(Boolean).pop() || path;
    const encoded = normalized.split('/').map(encodeSegment).join('/');
    let href = encoded;
    if (normalized.startsWith('//')) href = 'file:' + encoded;
    else if (normalized.startsWith('/')) href = 'file://' + encoded;
    else if (/^[A-Za-z]:\//.test(normalized)) href = 'file:///' + encoded.replace(/^([A-Za-z])%3A/i, '$1:');
    return '[' + label(filename) + '](' + href + ')';
  }).join('\n');
}

/** Keep the bytes in the document so export and other windows can read them. */
export function markdownAttachment(blob: Blob, filename: string, signal: AbortSignal): Promise<string> {
  const mime = rasterImage.test(blob.type) ? blob.type.toLowerCase() : 'application/octet-stream';
  return new Promise((resolve, reject) => {
    if (signal.aborted) { reject(new DOMException('已取消', 'AbortError')); return; }
    const reader = new FileReader();
    const abort = () => reader.abort();
    signal.addEventListener('abort', abort, { once: true });
    reader.onloadend = () => signal.removeEventListener('abort', abort);
    reader.onerror = () => reject(reader.error || new Error('附件读取失败'));
    reader.onabort = () => reject(new DOMException('已取消', 'AbortError'));
    reader.onload = () => {
      const marker = mime.startsWith('image/') ? '!' : '';
      resolve(marker + '[' + label(filename) + '](' + reader.result + ')');
    };
    reader.readAsDataURL(blob.slice(0, blob.size, mime));
  });
}

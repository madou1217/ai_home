import type { HLJSApi } from 'highlight.js';

// 全量语法包按需加载：首帧不解析约 190 个语法定义，代码块先以纯文本出现，
// 加载完成后原地替换为高亮结果。Markdown Studio、Chat、文件预览与 Diff 视图共用同一份实例与缓存。
let highlighter: Promise<HLJSApi> | null = null;

export function loadHighlighter(): Promise<HLJSApi> {
  highlighter ??= import('highlight.js').then((module) => module.default);
  return highlighter;
}

const aliases: Record<string, string> = {
  'c#': 'csharp',
  cs: 'csharp',
  'c++': 'cpp',
  cc: 'cpp',
  cxx: 'cpp',
  hpp: 'cpp',
  h: 'c',
  golang: 'go',
  py: 'python',
  rb: 'ruby',
  rs: 'rust',
  kt: 'kotlin',
  kts: 'kotlin',
  objc: 'objectivec',
  'objective-c': 'objectivec',
  ps1: 'powershell',
  pwsh: 'powershell',
  sh: 'bash',
  shell: 'bash',
  zsh: 'bash',
  fish: 'bash',
  curl: 'bash',
  git: 'bash',
  console: 'shell',
  yml: 'yaml',
  yaml: 'yaml',
  md: 'markdown',
  mdx: 'markdown',
  rmd: 'markdown',
  tex: 'latex',
  proto: 'protobuf',
  docker: 'dockerfile',
  dockerfile: 'dockerfile',
  make: 'makefile',
  makefile: 'makefile',
  jsonc: 'json',
  json5: 'json',
  jsonl: 'json',
  lock: 'json',
  js: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  jsx: 'javascript',
  ts: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  tsx: 'typescript',
  html: 'xml',
  htm: 'xml',
  xhtml: 'xml',
  svg: 'xml',
  vue: 'xml',
  svelte: 'xml',
  astro: 'xml',
  scss: 'scss',
  sass: 'scss',
  less: 'less',
  css: 'css',
  graphql: 'graphql',
  gql: 'graphql',
  nginx: 'nginx',
  caddy: 'nginx',
  conf: 'ini',
  cfg: 'ini',
  ini: 'ini',
  toml: 'ini',
  env: 'properties',
  dotenv: 'properties',
  hcl: 'ini',
  tf: 'ini',
  terraform: 'ini',
  diff: 'diff',
  patch: 'diff',
  plsql: 'sql',
  mysql: 'sql',
  hrl: 'erlang',
  fsx: 'fsharp',
  jl: 'julia',
  asm: 'x86asm',
  nasm: 'x86asm',
  x86: 'x86asm',
  zig: 'rust',
  dart: 'dart',
  lua: 'lua',
  plain: 'text',
  plaintext: 'text',
  txt: 'text',
  text: 'text',
  output: 'text',
  log: 'text',
  csv: 'text',
  tsv: 'text',
  math: 'text',
  mermaid: 'text',
};

export const MAX_HIGHLIGHT_CHARS = 120_000;
export const MAX_AUTO_DETECT_CHARS = 10_000;
const CACHE_LIMIT = 240;
const MAX_CACHE_BYTES = 2 * 1024 * 1024;
const htmlCache = new Map<string, string | null>();
let htmlCacheBytes = 0;

function cacheEntryBytes(key: string, value: string | null): number {
  return (key.length + (value?.length || 0)) * 2 + 128;
}

// normalizeLanguage 返回 highlight.js 可解析的语言名；'text' 表示按纯文本渲染。
export function normalizeLanguage(raw: string): string {
  const value = String(raw || '').trim().toLowerCase();
  if (!value) return '';
  return aliases[value] || value;
}

export function escapeHtml(raw: string): string {
  return String(raw)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

export function shouldHighlight(body: string, language: string): boolean {
  const normalized = normalizeLanguage(language);
  return Boolean(body)
    && normalized !== 'text'
    && body.length <= MAX_HIGHLIGHT_CHARS
    && (Boolean(normalized) || body.length <= MAX_AUTO_DETECT_CHARS);
}

/** 统一语法高亮入口（带 LRU 缓存）。返回 null 表示保持纯文本。 */
export function highlightCodeHtml(hljs: HLJSApi, body: string, rawLanguage: string): string | null {
  const normalized = normalizeLanguage(rawLanguage);
  if (!body || normalized === 'text' || body.length > MAX_HIGHLIGHT_CHARS) return null;
  const cacheKey = `${normalized}\u0000${body}`;
  const cached = htmlCache.get(cacheKey);
  if (cached !== undefined) {
    // 刷新 LRU 顺序
    htmlCache.delete(cacheKey);
    htmlCache.set(cacheKey, cached);
    return cached;
  }

  let result: string | null = null;
  try {
    if (normalized) {
      if (hljs.getLanguage(normalized)) {
        result = hljs.highlight(body, { language: normalized, ignoreIllegals: true }).value;
      }
    } else if (body.length <= MAX_AUTO_DETECT_CHARS) {
      const detected = hljs.highlightAuto(body);
      result = detected.relevance >= 5 ? detected.value : null;
    }
  } catch {
    result = null;
  }

  const entryBytes = cacheEntryBytes(cacheKey, result);
  if (body.length <= 20_000 && entryBytes <= MAX_CACHE_BYTES) {
    while (htmlCache.size >= CACHE_LIMIT || htmlCacheBytes + entryBytes > MAX_CACHE_BYTES) {
      const oldest = htmlCache.keys().next().value;
      if (oldest === undefined) break;
      htmlCacheBytes -= cacheEntryBytes(oldest, htmlCache.get(oldest) ?? null);
      htmlCache.delete(oldest);
    }
    htmlCache.set(cacheKey, result);
    htmlCacheBytes += entryBytes;
  }
  return result;
}

/**
 * 将 highlight.js 输出的整段 HTML 按行拆分，并跨换行自动闭合/重开 <span>，
 * 确保带行号代码视图与 Unified Diff 视图中多行注释、模板字符串都能保持正确着色。
 */
export function splitBalancedHtmlLines(html: string): string[] {
  const lines: string[] = [];
  const openTags: string[] = [];
  const segments = html.split('\n');
  const tagPattern = /<(\/?)span([^>]*)>/g;

  for (let i = 0; i < segments.length; i += 1) {
    const rawLine = segments[i];
    const prefix = openTags.join('');
    let match: RegExpExecArray | null;
    tagPattern.lastIndex = 0;
    while ((match = tagPattern.exec(rawLine)) !== null) {
      if (match[1] === '/') {
        openTags.pop();
      } else {
        openTags.push(`<span${match[2]}>`);
      }
    }
    const suffix = '</span>'.repeat(openTags.length);
    lines.push(`${prefix}${rawLine}${suffix}`);
  }
  return lines;
}

export function highlightCodeLines(hljs: HLJSApi, body: string, rawLanguage: string): string[] {
  const normalized = body.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  const html = highlightCodeHtml(hljs, normalized, rawLanguage);
  if (html === null) {
    return normalized.split('\n').map(escapeHtml);
  }
  return splitBalancedHtmlLines(html);
}

/** 轻量单行高亮（供 Unified Diff 按文件语言着行内 token）。 */
export function highlightSingleLineHtml(hljs: HLJSApi, line: string, rawLanguage: string): string {
  const normalized = normalizeLanguage(rawLanguage);
  if (!line || normalized === 'text' || !normalized) return escapeHtml(line);
  try {
    if (!hljs.getLanguage(normalized)) return escapeHtml(line);
    return hljs.highlight(line, { language: normalized, ignoreIllegals: true }).value;
  } catch {
    return escapeHtml(line);
  }
}

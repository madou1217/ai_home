import type { HLJSApi } from 'highlight.js';

// 全量语法包按需加载：首帧不解析约 190 个语法定义，代码块先以纯文本出现，
// 加载完成后原地替换为高亮结果。桌面端与 WebUI 共用同一份缓存。
let highlighter: Promise<HLJSApi> | null = null;

export function loadHighlighter(): Promise<HLJSApi> {
  highlighter ??= import('highlight.js').then(module => module.default);
  return highlighter;
}

// Markdown 围栏里常见的写法与 highlight.js 注册名并不总是一致：
// c# / cs、c++、sh / zsh、yml、ps1、vue / svelte 等先在这里归一，
// 未列出的名称直接交给 highlight.js 的别名表解析。
const aliases: Record<string, string> = {
  'c#': 'csharp',
  cs: 'csharp',
  'c++': 'cpp',
  cc: 'cpp',
  cxx: 'cpp',
  hpp: 'cpp',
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
  md: 'markdown',
  mdx: 'markdown',
  rmd: 'markdown',
  tex: 'latex',
  proto: 'protobuf',
  docker: 'dockerfile',
  make: 'makefile',
  jsonc: 'json',
  json5: 'json',
  jsonl: 'json',
  html: 'xml',
  htm: 'xml',
  xhtml: 'xml',
  svg: 'xml',
  vue: 'xml',
  svelte: 'xml',
  astro: 'xml',
  plsql: 'sql',
  mysql: 'sql',
  env: 'properties',
  dotenv: 'properties',
  hcl: 'ini',
  tf: 'ini',
  terraform: 'ini',
  hrl: 'erlang',
  fsx: 'fsharp',
  jl: 'julia',
  asm: 'x86asm',
  nasm: 'x86asm',
  x86: 'x86asm',
  plain: 'text',
  plaintext: 'text',
  txt: 'text',
  output: 'text',
  log: 'text',
  csv: 'text',
  tsv: 'text',
  math: 'text',
  mermaid: 'text'
};

// normalizeLanguage 返回 highlight.js 可解析的语言名；'text' 表示按纯文本渲染。
export function normalizeLanguage(raw: string): string {
  const value = raw.trim().toLowerCase();
  if (!value) return '';
  return aliases[value] || value;
}

import { defaultUrlTransform } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import { remarkCallouts } from '@/features/markdown-editor/markdown-callouts';
import { remarkRawMermaid } from '@/features/markdown-editor/markdown-raw-mermaid';
import { isTextTreeParagraph } from '@/features/markdown-editor/markdown-text-tree';

/** 全站唯一 Markdown 解析管线插件集（Chat、文件预览、Markdown Studio 共用）。 */
export const SHARED_REMARK_PLUGINS = [remarkGfm, remarkMath, remarkCallouts];

export { remarkRawMermaid, isTextTreeParagraph };

const rasterData = /^data:image\/(?:png|jpeg|gif|webp|avif|bmp|x-icon|vnd\.microsoft\.icon);base64,/i;
const downloadData = /^data:application\/octet-stream;base64,[A-Za-z0-9+/=]*$/i;

// 统一放行内联图片（data:image/）与 file:// 引用；其余仍走 react-markdown 默认安全清洗。
export function normalizeMarkdownUrl(url: string, key: string): string {
  if (key === 'src' && rasterData.test(url)) return url;
  if (key === 'src' && /^data:image\//i.test(url)) return url;
  if (key === 'href' && downloadData.test(url)) return url;
  if (/^file:\/\//i.test(url)) return url;
  return defaultUrlTransform(url);
}

export const MARKDOWN_STUDIO_PATH = '/studio/markdown-editor';

export function legacyMarkdownLocation(pathname: string, search: string, hash: string) {
  if (pathname !== '/toolkit') return;
  const params = new URLSearchParams(search);
  if (params.get('panel') !== 'markdown-editor') return;
  params.delete('panel');
  return { pathname: MARKDOWN_STUDIO_PATH, search: params.toString(), hash };
}

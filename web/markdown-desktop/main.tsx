import '../../native/desktop/release-control.js';
import { createElement, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { ConfigProvider, theme } from 'antd';
import EditorWorker from 'monaco-editor/editor/editor.worker?worker';
import 'antd/dist/reset.css';
import '@/styles/design-tokens.css';
import { markdownAppLayout } from '@/features/markdown-editor/MarkdownAppFrame';
import MarkdownEditorPanel from '@/features/markdown-editor/MarkdownEditorPanel';
import { desktopMarkdown } from '../../markdown-desktop/bridge';
import { launcher, services } from './services';
import './window.css';

Object.assign(self, { MonacoEnvironment: { getWorker: () => new EditorWorker() } });
const scheme = matchMedia('(prefers-color-scheme: dark)');
const root = document.documentElement;
if (desktopMarkdown) {
  root.dataset.mdPlatform = /Mac/.test(navigator.platform) ? 'macos' : /Win/.test(navigator.platform) ? 'windows' : 'linux';
}
root.dataset.theme = scheme.matches ? 'dark' : 'light';
function Desktop() {
  const [dark, setDark] = useState(scheme.matches);
  useEffect(() => {
    const sync = () => setDark(scheme.matches);
    scheme.addEventListener('change', sync);
    return () => scheme.removeEventListener('change', sync);
  }, []);
  useEffect(() => { document.documentElement.dataset.theme = dark ? 'dark' : 'light'; }, [dark]);
  return <ConfigProvider theme={{ algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm }}>
    <MarkdownEditorPanel layout={markdownAppLayout} releaseControl={desktopMarkdown && createElement('aih-release-control', { product: 'AIH Markdown' })} desktop={desktopMarkdown} services={desktopMarkdown && services} launcher={desktopMarkdown && launcher} />
  </ConfigProvider>;
}
createRoot(document.getElementById('root')!).render(<Desktop />);

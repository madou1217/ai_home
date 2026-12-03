import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { ConfigProvider, theme } from 'antd';
import EditorWorker from 'monaco-editor/editor/editor.worker?worker';
import 'antd/dist/reset.css';
import '@/styles/design-tokens.css';
import MarkdownEditorPanel from '@/features/markdown-editor/MarkdownEditorPanel';
import { desktopMarkdown } from '../../markdown-desktop/bridge';
import { openLauncher, services } from './services';
import './window.css';

Object.assign(self, { MonacoEnvironment: { getWorker: () => new EditorWorker() } });
const scheme = matchMedia('(prefers-color-scheme: dark)');
function Desktop() {
  const [dark, setDark] = useState(scheme.matches);
  useEffect(() => {
    const sync = () => setDark(scheme.matches);
    scheme.addEventListener('change', sync);
    return () => scheme.removeEventListener('change', sync);
  }, []);
  useEffect(() => { document.documentElement.dataset.theme = dark ? 'dark' : 'light'; }, [dark]);
  return <ConfigProvider theme={{ algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm }}>
    <MarkdownEditorPanel desktop={desktopMarkdown} services={desktopMarkdown && services} openLauncher={desktopMarkdown && openLauncher} />
  </ConfigProvider>;
}
createRoot(document.getElementById('root')!).render(<Desktop />);

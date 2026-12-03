import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

const here = (path: string) => fileURLToPath(new URL(path, import.meta.url));
export default defineConfig({
  root: here('./'),
  base: './',
  plugins: [react()],
  resolve: { alias: { '@': here('../src/') } },
  build: { target: 'es2022', outDir: here('../../markdown-desktop/dist/'), emptyOutDir: true }
});

import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const EXCALIDRAW_CORE_FONTS = [
  'Assistant',
  'Cascadia',
  'ComicShanns',
  'Excalifont',
  'Liberation',
  'Lilita',
  'Nunito',
  'Virgil',
];

function excalidrawAssetsPlugin(): Plugin {
  const fontsSrcRoot = path.resolve(
    __dirname,
    'node_modules/@excalidraw/excalidraw/dist/prod/fonts'
  );
  const fontsDestRoot = path.resolve(__dirname, 'dist/excalidraw-assets/fonts');

  return {
    name: 'owl-excalidraw-offline-fonts',
    configureServer(server) {
      server.middlewares.use('/excalidraw-assets/fonts/', (req, res, next) => {
        const rawUrl = (req.url || '').split('?')[0].replace(/^\/+/, '');
        if (!rawUrl || rawUrl.includes('..') || rawUrl.includes('\\')) {
          next();
          return;
        }
        const candidate = path.resolve(fontsSrcRoot, rawUrl);
        if (!candidate.startsWith(fontsSrcRoot + path.sep) || !fs.existsSync(candidate)) {
          next();
          return;
        }
        if (candidate.endsWith('.woff2')) {
          res.setHeader('Content-Type', 'font/woff2');
        }
        res.setHeader('Cache-Control', 'public, max-age=86400');
        fs.createReadStream(candidate).pipe(res);
      });
    },
    closeBundle() {
      if (!fs.existsSync(fontsSrcRoot)) return;
      fs.mkdirSync(fontsDestRoot, { recursive: true });
      for (const family of EXCALIDRAW_CORE_FONTS) {
        const src = path.join(fontsSrcRoot, family);
        const dest = path.join(fontsDestRoot, family);
        if (fs.existsSync(src)) {
          fs.cpSync(src, dest, { recursive: true, force: true });
        }
      }
    },
  };
}

export default defineConfig({
  plugins: [react(), excalidrawAssetsPlugin()],
  define: {
    'process.env.IS_PREACT': JSON.stringify('false'),
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:18420',
        changeOrigin: true,
      },
      '/plugins': {
        target: 'http://127.0.0.1:18420',
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
  },
});

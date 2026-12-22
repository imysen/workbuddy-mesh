import {defineConfig} from 'vite';
import react from '@vitejs/plugin-react';
import {fileURLToPath, URL} from 'node:url';

const target = `http://127.0.0.1:${Number(process.env.MOCK_PORT || 18780)}`;

export default defineConfig({
  base: './',
  plugins: [react()],
  resolve: {alias: {'@': fileURLToPath(new URL('./src', import.meta.url))}},
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: {
      '/api/v1': {target, ws: true, changeOrigin: false},
      '/v1': {target, changeOrigin: false},
    },
  },
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes('/node_modules/@xterm/')) return 'terminal';
          if (id.includes('/node_modules/react-dom/')) return 'react-dom';
        },
      },
    },
  },
});

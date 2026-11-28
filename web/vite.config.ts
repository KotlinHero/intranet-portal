import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// 产物直接进 Go 的 embed 目录：内部 webui 用 go:embed static 打包。
// 构建前先删空（emptyOutDir），避免旧 hash 资源堆积。
export default defineConfig({
  plugins: [react()],
  base: '/',
  build: {
    outDir: '../internal/webui/static',
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    // 本地开发：npm run dev 时把 /api 打到本机 portal
    proxy: { '/api': 'http://127.0.0.1:9000' },
  },
});

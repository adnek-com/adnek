/// <reference types="vitest/config" />
import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// ADNEK_DEV_BACKEND points a second dev server at another backend (e.g. a QA instance).
const backend = process.env.ADNEK_DEV_BACKEND || 'http://localhost:8080'
// OAuth endpoints by prefix; /oauth/consent stays with the SPA.
const proxied = [
  '/api',
  '/mcp',
  '/adnek.js',
  '/adnek-ext.js',
  '/adnek-hm.js',
  '/adnek-errors.js',
  '/oauth/authorize',
  '/oauth/token',
  '/oauth/revoke',
]

export default defineConfig({
  // The router plugin must run before react() so generated routes get transformed.
  plugins: [tanstackRouter({ target: 'react', autoCodeSplitting: true }), react(), tailwindcss()],
  // Account-menu footer; `make build` can pass VERSION (git describe), else "dev".
  define: { __APP_VERSION__: JSON.stringify(process.env.VERSION || 'dev') },
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    proxy: Object.fromEntries(
      // ^/source$: the AGPL source redirect (About), exact so SPA paths starting with /source stay here.
      [...proxied, '/oauth/register', '/.well-known', '^/source$'].map((p) => [p, backend]),
    ),
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // The lazy chart chunk carries tree-shaken ECharts (~560 kB min); the entry stays ≤ 350 kB.
    chunkSizeWarningLimit: 600,
    rolldownOptions: {
      // React changes less often than the app: its own long-cached chunk, preloaded with the entry.
      output: {
        codeSplitting: {
          groups: [{ name: 'react', test: /node_modules[\\/](react|react-dom|scheduler)[\\/]/ }],
        },
      },
    },
  },
  test: { environment: 'jsdom', setupFiles: ['./src/test-setup.ts'] },
})

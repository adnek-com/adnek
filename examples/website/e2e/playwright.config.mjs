import { defineConfig } from '@playwright/test'

const port = Number(process.env.SITE_PORT || 4321)

export default defineConfig({
  testDir: '.',
  timeout: 120_000,
  reporter: 'list',
  use: {
    baseURL: `http://localhost:${port}`,
    // adnek drops bot user agents (HeadlessChrome included) with a 202: send a normal desktop Chrome UA.
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    // Only for a test stack with a self-signed certificate (Caddy `tls internal`).
    ignoreHTTPSErrors: process.env.ADNEK_INSECURE_TLS === '1',
  },
  webServer: {
    command: 'node ../serve.mjs',
    url: `http://localhost:${port}/`,
    env: { PORT: String(port), ADNEK_URL: process.env.ADNEK_URL || '', ADNEK_SITE: process.env.ADNEK_SITE || '' },
    reuseExistingServer: false,
  },
})

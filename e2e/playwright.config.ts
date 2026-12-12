import { defineConfig, devices } from '@playwright/test'
import { baseURL } from './lib/stack'

// adnek drops bot user agents (HeadlessChrome included) with a 202: browse as a normal desktop Chrome.
const userAgent =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36'

export default defineConfig({
  testDir: 'tests',
  globalSetup: './global-setup.ts',
  globalTeardown: './global-teardown.ts',
  // One stack, shared state (users, sites): run files one after another, each file independent of the others.
  workers: 1,
  fullyParallel: false,
  timeout: 120_000,
  expect: { timeout: 10_000 },
  retries: process.env.CI ? 1 : 0,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }], ['github']] : [['list'], ['html', { open: 'never' }]],
  use: {
    baseURL,
    userAgent,
    locale: 'en-US',
    timezoneId: 'UTC',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    { name: 'first-run', testMatch: /01-first-run\.spec\.ts/, use: { ...devices['Desktop Chrome'], userAgent } },
    {
      name: 'acceptance',
      testIgnore: /01-first-run\.spec\.ts/,
      dependencies: ['first-run'],
      use: { ...devices['Desktop Chrome'], userAgent },
    },
  ],
})

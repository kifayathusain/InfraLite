import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './tests',
  workers: 1,
  use: {
    baseURL: process.env.INFRALITE_TEST_BASE_URL,
    channel: process.env.INFRALITE_BROWSER_CHANNEL || 'chromium',
    trace: 'off',
    screenshot: 'off',
    video: 'off',
  },
})

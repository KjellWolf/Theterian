const { defineConfig } = require('@playwright/test');

const local = !process.env.BASE_URL;

module.exports = defineConfig({
  testDir: './tests/e2e',
  workers: 1,
  globalSetup: local ? './tests/e2e/global-setup.js' : undefined,
  timeout: 90000,
  expect: { timeout: 10000 },
  use: {
    baseURL: process.env.BASE_URL || 'https://127.0.0.1:18443',
    ignoreHTTPSErrors: true,
    storageState: local ? 'tmp/e2e-storage-state.json' : undefined,
    browserName: 'chromium',
    launchOptions: process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {},
    headless: true,
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure'
  },
  reporter: [['list'], ['html', { open: 'never' }]],
  webServer: local ? {
    command: 'bash tests/e2e/test-server.sh',
    url: 'https://127.0.0.1:18443',
    ignoreHTTPSErrors: true,
    timeout: 120000,
    reuseExistingServer: false
  } : undefined
});

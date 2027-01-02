// The way to the login and back, in a real browser. The Go tests
// TestTheLoginInABrowser and TestJoiningInABrowser each start one of the files. See ../../../README.md.
import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: '.',
  testMatch: process.env.E2E_TEST ?? 'account.js',
  // Each leaves its own report.
  outputDir: `../results-login/${process.env.E2E_TEST ?? 'account.js'}`,
  workers: 1,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never', outputFolder: `../report-login/${process.env.E2E_TEST ?? 'account.js'}` }]] : 'list',
  use: { baseURL: 'http://localhost:8199', actionTimeout: 10_000, trace: 'retain-on-failure' },
});

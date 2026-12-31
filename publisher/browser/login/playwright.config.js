// The way from the console to the login and back, in a real browser. The Go test
// TestTheLoginInABrowser starts this. See ../../../README.md.
import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: '.',
  testMatch: 'account.js',
  outputDir: '../results-login',
  workers: 1,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never', outputFolder: '../report-login' }]] : 'list',
  use: { baseURL: 'http://localhost:8199', actionTimeout: 10_000, trace: 'retain-on-failure' },
});

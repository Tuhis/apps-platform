// Tests of the console's pages, against the gallery. See ../../README.md.
import { defineConfig } from '@playwright/test';

const listen = process.env.GALLERY || '127.0.0.1:8099'; // another one for a second run beside the first

export default defineConfig({
  testDir: '.',
  outputDir: 'results',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  workers: process.env.CI ? '100%' : 2,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never', outputFolder: 'report' }]] : 'line',
  use: { baseURL: `http://${listen}` },
  projects: [
    { name: 'chromium', use: { browserName: 'chromium' } },
    // WEBKIT is the address of a browser in a container, for a system that
    // Playwright has none for. ../../README.md says how to start it.
    { name: 'webkit', use: { browserName: 'webkit', ...(process.env.WEBKIT && { connectOptions: { wsEndpoint: process.env.WEBKIT } }) } },
  ],
  webServer: { command: `go run ./gallery -listen ${listen}`, cwd: '..', url: `http://${listen}/gallery`, timeout: 120_000, reuseExistingServer: false },
});

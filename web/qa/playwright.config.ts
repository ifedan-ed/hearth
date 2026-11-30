// The click-through walkthrough (docs/qa/walkthrough.md): against a running
// Hearth at QA_URL (a local scripts/e2e-server.sh, or live with a test
// account), at desktop and phone width. Not part of the regular suite.
import { defineConfig, devices } from '@playwright/test'

export default defineConfig({
  testDir: '.',
  timeout: 1_200_000,
  expect: { timeout: 10_000 },
  workers: 1,
  reporter: [['list']],
  outputDir: '../test-results/qa',
  use: { baseURL: process.env.QA_URL ?? 'http://localhost:18991', screenshot: 'off', trace: 'off', actionTimeout: 5_000, navigationTimeout: 20_000 },
  projects: [
    { name: 'seed', testMatch: /seed\.ts/ },
    { name: 'desktop', testMatch: /walk\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    { name: 'phone', testMatch: /walk\.ts/, use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
  ],
})

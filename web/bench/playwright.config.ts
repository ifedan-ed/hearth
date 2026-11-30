// The speed comparison with Nextcloud (scripts/bench/README.md): the same
// folders opened in Nextcloud Files and in Hearth's Files, cold (empty
// cache) and warm, at desktop and phone width. Not part of the normal test
// run: npx playwright test -c bench
import { defineConfig, devices } from '@playwright/test'

export default defineConfig({
  testDir: '.',
  timeout: 120_000,
  workers: 1,
  reporter: [['list']],
  outputDir: '../test-results/bench',
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    { name: 'phone', use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 } } },
  ],
})

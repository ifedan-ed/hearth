// The Safari check's own runner (scripts/ci/safari-calls.sh, on a Mac):
// no Hearth server, one LiveKit, one test after the other.
import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: '.',
  timeout: 180_000,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  outputDir: '../test-results',
  projects: [{ name: 'safari' }],
})

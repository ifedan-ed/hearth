// The go-live check (golive/golive.spec.ts): one walk through the apps a
// person uses every day, against a running Hearth (E2E_BASE_URL)
// with two temporary accounts, at desktop size in Chromium and on an
// iPhone in WebKit. It is never part of the everyday suite (its own
// folder, its own config) and starts no test server.
//
// Its one setting is the file golive/run.env (never committed: .gitignore),
// lines of E2E_BASE_URL, GOLIVE_A, GOLIVE_B and GOLIVE_PASSWORD, which
// scripts/golive-dell.sh writes, copies to the test machine with the
// specs and removes after the run (web/e2e/README.md, "The go-live
// check"). Without it the check refuses to run.
import { existsSync, readFileSync } from 'node:fs'
import { defineConfig, devices } from '@playwright/test'

const runEnv = new URL('golive/run.env', import.meta.url)
if (!existsSync(runEnv)) throw new Error('the go-live check needs web/golive/run.env (scripts/golive-dell.sh writes it)')
for (const line of readFileSync(runEnv, 'utf8').split('\n')) {
  const m = /^([A-Z0-9_]+)=(.*)$/.exec(line.trim())
  if (m) process.env[m[1]] = m[2]
}
for (const k of ['E2E_BASE_URL', 'GOLIVE_A', 'GOLIVE_B', 'GOLIVE_PASSWORD']) {
  if (!process.env[k]) throw new Error(`web/golive/run.env has no ${k}`)
}

// The browsers' stand-in camera and microphone, for the call (Chromium;
// WebKit's own stand-ins are on in Playwright's build).
const chromeArgs = ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required']

export default defineConfig({
  testDir: 'golive',
  // Live answers slower than a test server, and Office draws in seconds.
  timeout: 240_000,
  expect: { timeout: 20_000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  outputDir: 'test-results/golive',
  use: {
    baseURL: process.env.E2E_BASE_URL,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 }, launchOptions: { args: chromeArgs } } },
    { name: 'iphone', use: { ...devices['iPhone 15'] } },
    // The opt-in checks also exercise a touch browser with Chromium's media stack.
    ...(process.env.GOLIVE_MEETING_ORIGIN || process.env.GOLIVE_FILES === '1' || process.env.GOLIVE_REFS === '1' || process.env.GOLIVE_SPACES === '1' || process.env.GOLIVE_PDF === '1' || process.env.GOLIVE_TALK === '1' ? [{
      name: 'phone',
      testMatch: /\/(meetings|spaces|pdf|talk-recovery|file-names|reference-add)\.spec\.ts$/,
      use: { ...devices['Pixel 7'], viewport: { width: 390, height: 844 }, launchOptions: { args: chromeArgs } },
    }] : []),
  ],
})

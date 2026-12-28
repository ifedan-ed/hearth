// Recording a call for real (talk-recording.spec.ts): playwright.config.ts
// with LiveKit and its recorder, whose image takes 4 GB of disk and is
// fetched on first use, so the server gets longer to start. On a test
// machine:
//
//   the test runner playwright WORKTREE --config recorder.config.ts talk-recording --project desktop
import './e2e/recorder-on'
import { defineConfig, type PlaywrightTestConfig } from '@playwright/test'
import config from './playwright.config'

export default defineConfig({
  ...config,
  webServer: { ...(config.webServer as Exclude<PlaywrightTestConfig['webServer'], unknown[] | undefined>), timeout: 1_200_000 },
})

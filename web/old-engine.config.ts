// The older-engine lane whole (AGENTS.md, "Browsers"): playwright.config.ts
// with E2E_OLD_ENGINE=1, for a runner that passes Playwright's arguments
// but not that variable (the test runner on a test machine):
//
//   the test runner playwright WORKTREE --config old-engine.config.ts \
//     --project old-desktop --project old-phone --project old-iphone
//
// The same run as `E2E_OLD_ENGINE=1 npx playwright test --project ...`.
import './e2e/old-engine-on'
export { default } from './playwright.config'

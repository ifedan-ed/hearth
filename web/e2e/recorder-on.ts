// Switches on a real LiveKit with its recorder (E2E_CALLS=1,
// E2E_RECORDER=1) before playwright.config.ts is read: imported first by
// recorder.config.ts.
process.env.E2E_CALLS = '1'
process.env.E2E_RECORDER = '1'

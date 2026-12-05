// Switches the older-engine lane on (E2E_OLD_ENGINE=1) before
// playwright.config.ts is read: imported first by old-engine.config.ts,
// since an import runs before the importing file's own lines.
process.env.E2E_OLD_ENGINE = '1'

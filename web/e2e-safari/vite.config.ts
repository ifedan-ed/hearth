// Builds the Safari check's page (main.tsx) into .work/safari-page. The
// call's extras (whiteboard, breakout rooms) are left out: they need
// Hearth's server.
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  root: import.meta.dirname,
  publicDir: false,
  worker: { format: 'es' },
  plugins: [react(), {
    name: 'no-extras',
    enforce: 'pre',
    resolveId: (id) => id === './Extras' ? '\0no-extras' : null,
    load: (id) => id === '\0no-extras' ? 'export default () => null' : null,
  }],
  build: { outDir: '../../.work/safari-page', emptyOutDir: true, target: 'es2022' },
})

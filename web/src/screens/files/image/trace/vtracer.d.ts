// The tracer's glue as scripts/vtracer-browser.mjs hands it to the worker:
// its own declarations have no start.
declare module '@visioncortex/vtracer/pkg/vtracer_wasm.js' {
  export function start(module: WebAssembly.Module): void
  export function vectorize_rgba(rgba: Uint8Array, width: number, height: number, options: Record<string, unknown>): string
}

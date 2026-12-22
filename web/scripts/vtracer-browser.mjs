// VTracer's npm package is built for Node: the last lines of its glue read
// the WebAssembly from the disk and start it as the module loads. A
// browser's worker fetches it instead (screens/files/image/trace/
// trace.worker.ts), so here those lines become start(module), and the
// exports a browser module's. The lines are matched exactly: a new
// version that no longer has them stops the build.
const FROM_DISK = `const wasmPath = \`\${__dirname}/vtracer_wasm_bg.wasm\`;
const wasmBytes = require('fs').readFileSync(wasmPath);
const wasmModule = new WebAssembly.Module(wasmBytes);
let wasmInstance = new WebAssembly.Instance(wasmModule, __wbg_get_imports());
let wasm = wasmInstance.exports;
wasm.__wbindgen_start();`
const STARTED = `let wasm;
export function start(module) {
    wasm = new WebAssembly.Instance(module, __wbg_get_imports()).exports;
    wasm.__wbindgen_start();
}`

export function forBrowser(code) {
  if (!code.includes(FROM_DISK)) throw new Error('vtracer: the end of its glue is not what scripts/vtracer-browser.mjs changes')
  const out = code.replace(FROM_DISK, STARTED).replace(/^exports\.(\w+) = \1;$/gm, 'export { $1 };')
  if (/\brequire\(|^exports\./m.test(out)) throw new Error('vtracer: something of Node is left in its glue')
  return out
}

export const vtracerBrowser = () => ({
  name: 'vtracer-browser',
  enforce: 'pre',
  transform(code, id) {
    return id.split('?')[0].endsWith('@visioncortex/vtracer/pkg/vtracer_wasm.js') ? { code: forBrowser(code), map: null } : null
  },
})

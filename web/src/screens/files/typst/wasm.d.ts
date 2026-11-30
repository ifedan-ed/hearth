// The typst.ts packages' glue modules, imported by their files (the
// worker loads their WebAssembly itself, without the packages' Node
// shims): their types are the packages' own.
declare module '@myriaddreamin/typst-ts-web-compiler/pkg/typst_ts_web_compiler.mjs' {
  export * from '@myriaddreamin/typst-ts-web-compiler'
  export { default } from '@myriaddreamin/typst-ts-web-compiler'
}
declare module '@myriaddreamin/typst-ts-renderer/pkg/typst_ts_renderer.mjs' {
  export * from '@myriaddreamin/typst-ts-renderer'
  export { default } from '@myriaddreamin/typst-ts-renderer'
}

// Bitwarden's second account encryption ("V2"): WebAssembly from
// crypt/vault, fetched only when a key or a value needs it, so a vault on
// the first encryption loads nothing more.
import type * as Module from '../../../crypt/pkg/hearth_vault_wasm.js'

export type V2 = typeof Module

let loader = async (): Promise<V2> => {
  const m = await import('../../../crypt/pkg/hearth_vault_wasm.js')
  await m.default()
  return m
}
let loaded: Promise<V2> | null = null

export function v2(): Promise<V2> {
  loaded ??= loader().catch((e) => {
    // A failed download is tried again the next time.
    loaded = null
    throw e
  })
  return loaded
}

// useV2 replaces how the module is loaded (tests in Node only).
export function useV2(f: () => Promise<V2>) {
  loader = f
}

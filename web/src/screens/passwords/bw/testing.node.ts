// For the tests only (never imported by the app): Argon2id from the Rust
// core's WebAssembly, loaded in Node.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import * as core from '../../../crypt/pkg/hearth_crypt_wasm.js'
import type { Argon2 } from './crypto'

let ready = false

export const nodeArgon2: Argon2 = async (password, salt, memoryKiB, passes, lanes) => {
  if (!ready) {
    core.initSync({ module: readFileSync(fileURLToPath(new URL('../../../crypt/pkg/hearth_crypt_wasm_bg.wasm', import.meta.url))) })
    ready = true
  }
  return core.argon2id(password, salt, memoryKiB, passes, lanes)
}

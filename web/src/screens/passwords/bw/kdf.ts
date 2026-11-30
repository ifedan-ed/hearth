// Argon2id for the vault's master key, from Hearth's Rust core in its
// Web Worker (web/src/crypt): browsers have no Argon2, and the worker
// keeps the page responsive while it runs (64 MiB, 3 passes).
import { call } from '../../../crypt/client'
import type { Argon2 } from './crypto'

export const argon2: Argon2 = (password, salt, memoryKiB, passes, lanes) => call('argon2id', { password, salt, memoryKiB, passes, lanes })

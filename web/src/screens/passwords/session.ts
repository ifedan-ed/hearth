// The Passwords session in this tab: the person's state from Hearth, and
// the unlocked vault (or none). It lives in this module's memory only and
// outlives the screen (moving to another app keeps the vault open until
// the auto-lock), never a reload. Locking wipes the keys and drops every
// decrypted item.
import { useSyncExternalStore } from 'react'
import { api, type Schemas } from '../../api/client'
import { b64, fromB64 } from './bw/bytes'
import { clearNow } from './bw/clipboard'
import { derive, makeAccount, openUserKey } from './bw/account'
import { BwError, DEFAULT_KDF, symKey, type Kdf } from './bw/crypto'
import { argon2 } from './bw/kdf'
import { subtitle } from './bw/model'
import { search } from './bw/search'
import { fetchSync, KeyChanged, Vault } from './bw/vault'
import { setFinder } from './live'

export type State = Schemas['PasswordsState']
export type Settings = State['settings']

type Snapshot = { state: State | null; vault: Vault | null; version: number }
let snap: Snapshot = { state: null, vault: null, version: 0 }
const subs = new Set<() => void>()

function set(next: Partial<Snapshot>) {
  snap = { ...snap, ...next, version: snap.version + 1 }
  for (const f of subs) f()
}

// changed tells the screens the vault's contents changed (after a save).
export function changed() {
  set({})
}

export function useSession(): Snapshot {
  return useSyncExternalStore((f) => (subs.add(f), () => subs.delete(f)), () => snap)
}

export const current = () => snap

export async function loadState(): Promise<State> {
  const st = await api<State>('GET', '/passwords')
  set({ state: st })
  return st
}

export function setState(st: State) {
  set({ state: st })
  armTimer()
}

// derive for this account, with Argon2id from Hearth's core.
export const deriveFor = (password: string, email: string, kdf: Kdf) => derive(password, email, kdf, argon2)

// MIN_PASSWORD: a vault password guards everything; Bitwarden asks 12.
export const MIN_PASSWORD = 12

// setup makes the person's vault: the keys here, the account through
// Hearth, then opens it.
export async function setup(password: string, unlockWithSignin: boolean) {
  const st = snap.state!
  if (password.length < MIN_PASSWORD) throw new BwError(`Use at least ${MIN_PASSWORD} characters`)
  const a = await makeAccount(password, st.email, DEFAULT_KDF, argon2)
  const next = await api<State>('POST', '/passwords/account', {
    authHash: a.authHash, wrappedUserKey: a.wrappedUserKey, publicKey: a.publicKey, wrappedPrivateKey: a.wrappedPrivateKey,
    kdf: a.kdf, unlockWithSignin, userKey: unlockWithSignin ? b64(a.userKey.raw) : undefined,
  })
  set({ state: next })
  await opened(await Vault.open(next.email, a.userKey))
}

// unlockWithPassword opens the vault with the vault password, checked
// here against the wrapped key that comes with the vault's data.
export async function unlockWithPassword(password: string) {
  const st = snap.state!
  const sync = await fetchSync()
  const key = await openUserKey(sync, st.email, password, argon2)
  await opened(await Vault.open(st.email, key, sync))
}

// unlockWithSignin opens the vault with the key Hearth keeps sealed
// ("Unlock with Hearth's sign-in").
export async function unlockWithSignin() {
  const st = snap.state!
  const r = await api<{ userKey: string }>('POST', '/passwords/unlock')
  const key = await symKey(fromB64(r.userKey))
  await opened(await Vault.open(st.email, key).catch((e) => {
    outdated ||= e instanceof KeyChanged
    throw e
  }))
}

// outdated: the key Hearth keeps sealed no longer opens the vault (a
// Bitwarden app gave it a new one).
let outdated = false

// reseal gives Hearth the vault's new key to keep instead.
async function reseal(v: Vault) {
  const settings = snap.state?.settings
  if (!settings?.unlockWithSignin || !(outdated || v.rekeyed)) return
  outdated = v.rekeyed = false
  try {
    setState(await api<State>('PUT', '/passwords/settings', { settings, userKey: b64(v.userKeyBytes) }))
  } catch {
    // Tried again with the next change.
    outdated = true
  }
}

async function opened(v: Vault) {
  lockedHere = false
  v.onChange = () => {
    changed()
    void reseal(v)
  }
  // Only the vault password opens it now: back to the lock screen.
  v.onKeyChanged = () => {
    outdated = true
    lock()
  }
  set({ vault: v })
  setFinder((term) => search(v.items.filter((i) => !i.deletedDate), term).slice(0, 8).map((it) => ({
    href: `/passwords/item/${it.id}`, title: it.name, sub: subtitle(it), icon: 'key' as const,
  })))
  armTimer()
  void reseal(v)
}

// lockedHere: the person locked the vault, or it locked itself, in this
// tab: opening Passwords then waits for them instead of unlocking with
// Hearth's sign-in by itself.
let lockedHere = false
export const lockedByPerson = () => lockedHere

// lock wipes the keys and decrypted data, and empties a clipboard that
// still holds a copied secret.
export function lock() {
  lockedHere = true
  snap.vault?.wipe()
  setFinder(null)
  clearNow()
  clearTimeout(timer)
  set({ vault: null })
}

// ------------------------------------------------------------ auto-lock --

let timer: ReturnType<typeof setTimeout> | undefined

function armTimer() {
  clearTimeout(timer)
  lastTouch = Date.now()
  const mins = snap.state?.settings.autoLockMinutes
  if (!snap.vault || !mins) return
  timer = setTimeout(lock, mins * 60_000)
}

// touch counts as use of the vault (the screens call it on input), so the
// auto-lock counts minutes without use.
let lastTouch = 0
// overdue: the minutes have passed by the clock. A computer asleep and a
// frozen tab hold the timer, and the first key after must not start it
// anew.
function overdue() {
  const mins = snap.state?.settings.autoLockMinutes
  return !!snap.vault && !!mins && Date.now() - lastTouch >= mins * 60_000
}
export function touch() {
  const now = Date.now()
  if (overdue()) return lock()
  // At most once a second: input events come in bursts.
  if (now - lastTouch < 1000) return
  armTimer()
}
// Back to the tab: locked before anything is read.
if (typeof document !== 'undefined') document.addEventListener('visibilitychange', () => { if (!document.hidden && overdue()) lock() })

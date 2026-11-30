// Adding a security key happens on the vault's address, not Hearth's
// (docs/decisions.md, "Passwords: security keys"): a key belongs to one
// relying party, and Vaultwarden's is its own address, where Bitwarden's
// apps later use the key. This is Hearth's side of that one step:
//
// 1. keyPageURL: the address of Hearth's key page on the vault's address
//    (deploy/vaultwarden/pages/hearth-key.*), with Vaultwarden's creation
//    options and a random value in the fragment, which no server sees.
//    The settings dialog opens it in a new tab on the person's click.
// 2. The person touches their key there; the page sends the browser's
//    answer to Hearth's own /passwords-key.html (web/public), again in the
//    fragment, which hands it to this tab through a BroadcastChannel and
//    localStorage (both same-origin; the channel for a tab that is awake,
//    the stored copy for one a phone suspended), then closes itself.
// 3. waitForAnswer resolves with the answer carrying this dialog's random
//    value, and the dialog sends it to Vaultwarden through the relay.
//
// A new tab, not a frame: a key can be made in a frame of another space
// only in some browsers, and Hearth's pages forbid frames of other
// addresses. Hearth's opener policy (same-origin) cuts the tie to the
// tab, so the answer comes back by address, not by window.opener.
import { fromB64, toB64 } from '../../lib/base64'

// KEY names the channel and the stored copy (passwords-key.js uses the
// same name).
export const KEY = 'hearth-passwords-key'

function toB64u(b: Uint8Array): string {
  return toB64(b).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function fromB64u(s: string): Uint8Array {
  const std = s.replace(/-/g, '+').replace(/_/g, '/')
  return fromB64(std + '='.repeat((4 - (std.length % 4)) % 4))
}

// newNonce ties an answer to the dialog that asked for it.
export function newNonce(): string {
  return toB64u(crypto.getRandomValues(new Uint8Array(24)))
}

// keyPageURL is the key page's address for these creation options.
export function keyPageURL(publicUrl: string, nonce: string, options: Record<string, unknown>): string {
  const data = toB64u(new TextEncoder().encode(JSON.stringify({ n: nonce, o: options })))
  return `${publicUrl.replace(/\/+$/, '')}/hearth-key.html#${data}`
}

// readAnswer reads what the key page sent back: the answer if it carries
// this nonce, otherwise null (another dialog's, or not one at all).
export function readAnswer(raw: string, nonce: string): unknown {
  try {
    const got = JSON.parse(new TextDecoder().decode(fromB64u(raw))) as { n?: unknown; r?: unknown }
    return got.n === nonce && got.r && typeof got.r === 'object' ? got.r : null
  } catch {
    return null
  }
}

// stored is the copy passwords-key.js left in localStorage, if any; it is
// taken out once read. localStorage may be unavailable (private modes):
// then the channel alone carries the answer.
function takeStored(nonce: string): unknown {
  try {
    const raw = localStorage.getItem(KEY)
    const answer = raw ? readAnswer(raw, nonce) : null
    if (answer) localStorage.removeItem(KEY)
    return answer
  } catch {
    return null
  }
}

// waitForAnswer resolves with the key page's answer for this nonce,
// however it arrives, until the signal aborts (the dialog closed).
export function waitForAnswer(nonce: string, signal: AbortSignal): Promise<unknown> {
  return new Promise((resolve) => {
    const channel = new BroadcastChannel(KEY)
    const done = (answer: unknown) => {
      if (!answer) return
      stop()
      try {
        localStorage.removeItem(KEY)
      } catch {
        // nothing stored, or no storage
      }
      resolve(answer)
    }
    const look = () => done(takeStored(nonce))
    const onStorage = (e: StorageEvent) => {
      if (e.key === KEY && e.newValue) done(readAnswer(e.newValue, nonce))
    }
    const stop = () => {
      channel.close()
      window.removeEventListener('storage', onStorage)
      window.removeEventListener('focus', look)
      document.removeEventListener('visibilitychange', look)
    }
    channel.onmessage = (e: MessageEvent) => {
      if (typeof e.data === 'string') done(readAnswer(e.data, nonce))
    }
    window.addEventListener('storage', onStorage)
    window.addEventListener('focus', look)
    document.addEventListener('visibilitychange', look)
    signal.addEventListener('abort', stop, { once: true })
  })
}

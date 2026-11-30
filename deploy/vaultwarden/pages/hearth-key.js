// Adding a security key to a vault account's two-step login, on the
// vault's own address (docs/decisions.md, "Passwords: security keys").
//
// Why here and not in Hearth: Vaultwarden's WebAuthn relying party is its
// DOMAIN (vault.example), and Bitwarden's apps later sign in with the
// key from Bitwarden's connector pages on that same address. A browser
// creates a key for a relying party only on a page of that address, and
// Vaultwarden checks that the key was made there. So this one step runs
// here; everything else stays in Hearth.
//
// What this page can do: nothing but the browser's own ceremony. It holds
// no token and calls no API. Hearth's settings dialog asks Vaultwarden
// (through Hearth's relay, as the signed-in person) for the creation
// options and opens this page with them in the address's fragment (never
// sent to any server), with a random value of its own (n). After the
// person touches their key, the page sends the browser's answer back to
// Hearth's fixed address (HEARTH below, set when the image is built), in
// the fragment again; Hearth's dialog sends it through the relay to
// Vaultwarden, which accepts it only for the challenge it handed that
// account. Opened by anyone else, with options of their own, the answer
// still goes only to Hearth, where no dialog is waiting for it.
//
// Framing: refused (Caddy's policy on the live address, and the check
// below in any case), so no other page can put its own button over it.
'use strict'

// Hearth's address (the image's build argument HEARTH_URL).
const HEARTH = '__HEARTH_URL__'

const button = document.getElementById('add')
const error = document.getElementById('error')

// Bitwarden and Vaultwarden write binary values as base64url without
// padding.
function fromB64u(s) {
  const b = atob(s.replace(/-/g, '+').replace(/_/g, '/'))
  return Uint8Array.from(b, (c) => c.charCodeAt(0))
}

function toB64u(buf) {
  let s = ''
  for (const c of new Uint8Array(buf)) s += String.fromCharCode(c)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function fail(text) {
  error.textContent = text
  error.hidden = false
}

// request is what Hearth put in the fragment: {n, o} with o Vaultwarden's
// creation options (rp, user, challenge, pubKeyCredParams, timeout,
// attestation, authenticatorSelection, excludeCredentials).
function request() {
  try {
    const r = JSON.parse(new TextDecoder().decode(fromB64u(location.hash.slice(1))))
    if (typeof r.n !== 'string' || !/^[A-Za-z0-9_-]{16,64}$/.test(r.n) || typeof r.o !== 'object' || !r.o) return null
    return r
  } catch {
    return null
  }
}

// publicKey turns Vaultwarden's options into the browser's: the binary
// fields from text, and nothing the browser does not take.
function publicKey(o) {
  return {
    rp: o.rp,
    user: { ...o.user, id: fromB64u(o.user.id) },
    challenge: fromB64u(o.challenge),
    pubKeyCredParams: o.pubKeyCredParams,
    timeout: o.timeout,
    attestation: o.attestation,
    authenticatorSelection: o.authenticatorSelection,
    excludeCredentials: (o.excludeCredentials || []).map((c) => ({ ...c, id: fromB64u(c.id) })),
  }
}

async function add(r) {
  button.disabled = true
  error.hidden = true
  try {
    const cred = await navigator.credentials.create({ publicKey: publicKey(r.o) })
    // The answer as Vaultwarden takes it (its EnableWebauthnData's
    // deviceResponse).
    const answer = {
      id: cred.id,
      rawId: toB64u(cred.rawId),
      type: cred.type,
      response: {
        attestationObject: toB64u(cred.response.attestationObject),
        clientDataJSON: toB64u(cred.response.clientDataJSON),
      },
    }
    const back = toB64u(new TextEncoder().encode(JSON.stringify({ n: r.n, r: answer })))
    location.replace(HEARTH + '/passwords-key.html#' + back)
  } catch (e) {
    // The person cancelled, the key timed out, or it is already added
    // (InvalidStateError: the options list the account's keys).
    fail(e && e.name === 'InvalidStateError' ? 'This key is already added.' : 'The key was not added. Try again.')
    button.disabled = false
  }
}

const r = request()
if (window.top !== window) {
  fail('This page cannot run inside another page.')
} else if (!r || !window.PublicKeyCredential) {
  fail(window.PublicKeyCredential ? 'Open this page from Passwords settings.' : 'This browser cannot use security keys.')
} else {
  // A click starts the ceremony: Safari asks for one, and it is the
  // person's own act on this address.
  button.disabled = false
  button.addEventListener('click', () => add(r))
}

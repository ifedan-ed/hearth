// The hand-off with Hearth's key page on the vault's address: the page's
// address carries the options and the nonce in the fragment only; an
// answer is taken only with this dialog's nonce, whether it comes over
// the channel or as the stored copy a suspended tab finds, and the
// stored copy is taken out once read. The ceremony itself is tested in a
// browser (web/e2e/passwords.spec.ts) and the server's side in Go.
import { afterEach, describe, expect, it } from 'vitest'
import { KEY, keyPageURL, newNonce, readAnswer, waitForAnswer } from './securityKey'

// back is what the key page sends: base64url JSON of {n, r}.
function back(n: string, r: unknown): string {
  return btoa(JSON.stringify({ n, r })).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

afterEach(() => localStorage.clear())

describe('the key page hand-off', () => {
  it('puts the options and the nonce in the fragment of the key page', () => {
    const nonce = newNonce()
    expect(nonce).toMatch(/^[A-Za-z0-9_-]{32}$/)
    const url = new URL(keyPageURL('https://vault.example/', nonce, { challenge: 'abc', rp: { id: 'vault.example' } }))
    expect(url.origin + url.pathname).toBe('https://vault.example/hearth-key.html')
    expect(url.search).toBe('')
    const raw = url.hash.slice(1).replace(/-/g, '+').replace(/_/g, '/')
    expect(JSON.parse(atob(raw + '='.repeat((4 - (raw.length % 4)) % 4)))).toEqual({ n: nonce, o: { challenge: 'abc', rp: { id: 'vault.example' } } })
  })

  it('reads an answer only with its own nonce', () => {
    expect(readAnswer(back('mine', { id: 'k' }), 'mine')).toEqual({ id: 'k' })
    expect(readAnswer(back('other', { id: 'k' }), 'mine')).toBeNull()
    expect(readAnswer(back('mine', null), 'mine')).toBeNull()
    expect(readAnswer('not base64 !', 'mine')).toBeNull()
  })

  it('takes the answer from the channel', async () => {
    const ctl = new AbortController()
    const got = waitForAnswer('n1', ctl.signal)
    const ch = new BroadcastChannel(KEY)
    ch.postMessage(back('someone-else', { id: 'x' }))
    ch.postMessage(back('n1', { id: 'k1' }))
    ch.close()
    expect(await got).toEqual({ id: 'k1' })
  })

  it('takes the stored copy when the tab comes back, and removes it', async () => {
    const ctl = new AbortController()
    const got = waitForAnswer('n2', ctl.signal)
    localStorage.setItem(KEY, back('n2', { id: 'k2' }))
    window.dispatchEvent(new Event('focus'))
    expect(await got).toEqual({ id: 'k2' })
    expect(localStorage.getItem(KEY)).toBeNull()
  })

  it('leaves another dialog\'s stored copy alone', async () => {
    const ctl = new AbortController()
    let settled = false
    void waitForAnswer('n3', ctl.signal).then(() => (settled = true))
    localStorage.setItem(KEY, back('n4', { id: 'k4' }))
    window.dispatchEvent(new Event('focus'))
    await new Promise((r) => setTimeout(r, 20))
    expect(settled).toBe(false)
    expect(localStorage.getItem(KEY)).not.toBeNull()
    ctl.abort()
  })
})

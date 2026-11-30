// Talk's PRF input on the web is the Rust core's (crypt/vectors/talk.json),
// and a PRF result never stays in what is sent to the server.
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { keepPrf, PRF_INPUT_HEX, takePrf } from './prf'

describe('prf', () => {
  it('evaluates the core’s input', () => {
    const v = JSON.parse(readFileSync(resolve(__dirname, '../../../crypt/vectors/talk.json'), 'utf8'))
    expect(PRF_INPUT_HEX).toBe(v.vectors[0].prfInput)
  })
  it('keeps the secret out of the results and gives it once', () => {
    const first = new Uint8Array(32).fill(7).buffer
    const rest = keepPrf('cred', { prf: { results: { first } }, credProps: { rk: true } })
    expect(rest).toEqual({ credProps: { rk: true } })
    expect(takePrf()?.output).toEqual(new Uint8Array(32).fill(7))
    expect(takePrf()).toBeNull()
  })
  it('holds nothing for a passkey that gave no secret', () => {
    keepPrf('cred', { prf: { enabled: true } })
    expect(takePrf()).toBeNull()
  })
})

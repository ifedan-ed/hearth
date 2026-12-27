// A chat's numbers between servers: the same sealing number as the server
// works out, and people who keep the number first seen.
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

import { People, sealingNumber } from './farnumbers'

describe('a chat between servers', () => {
  it('has the sealing number the server works out', async () => {
    const vectors = JSON.parse(readFileSync(resolve(__dirname, '../../../../crypt/vectors/talk_sealing.json'), 'utf8')) as Array<{ host: string; room: number; number: string }>
    expect(vectors.length).toBeGreaterThan(0)
    for (const v of vectors) expect(String(await sealingNumber(v.host, v.room))).toBe(v.number)
  })

  it('keeps each person\'s number as first seen', () => {
    const p = new People()
    expect(p.add(12, 7)).toBe(true)
    expect(p.add(12, 7)).toBe(true)
    // The number of somebody else, and another for the same person.
    expect(p.add(12, 8)).toBe(false)
    expect(p.add(13, 7)).toBe(false)
    expect(p.add(0, 9)).toBe(false)
    expect([...p.here]).toEqual([[12, 7]])
    // Nobody else is kept from having the number that was refused.
    expect(p.add(13, 8)).toBe(true)
  })
})

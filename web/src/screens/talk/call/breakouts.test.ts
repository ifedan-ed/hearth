// Host actions can be waiting for Hearth while the original room goes.
import { beforeEach, expect, it, vi } from 'vitest'
import { broadcast, endForAll, visit } from './breakouts'

const client = vi.hoisted(() => ({
  api: vi.fn(), hangUp: vi.fn(), relay: vi.fn(), moveTo: vi.fn(),
  by: { base: () => '/calls/7', headers: () => ({}) }, room: {} as object | null,
}))
vi.mock('../../../api/client', () => ({ api: client.api }))
vi.mock('./live', () => ({
  getLive: () => ({ call: { id: 7 }, part: 0 }),
  breakoutWay: () => client.by,
  lkRoom: () => client.room,
  hangUp: client.hangUp, relay: client.relay, moveTo: client.moveTo,
}))

const relay = { url: 'wss://hearth.test', tickets: [{ room: 1, token: 'side' }] }
const ticket = { call: { id: 7 }, url: relay.url, token: 'side' }

beforeEach(() => {
  vi.clearAllMocks()
  client.room = {}
})

for (const change of ['another attempt', 'a reconnected room']) {
  for (const action of ['end', 'failed end', 'relay', 'visit']) {
    it('discards a late ' + action + ' after ' + change + ' for the same call', async () => {
      let release!: () => void
      let asked!: () => void
      const request = new Promise<void>((done) => { asked = done })
      const gate = new Promise<void>((done) => { release = done })
      client.api.mockImplementationOnce(async () => {
        asked()
        await gate
        if (action === 'failed end') throw new Error('Already over')
        return action === 'relay' ? relay : ticket
      })
      const pending = action === 'visit' ? visit(1) : action === 'relay' ? broadcast('Break') : endForAll()
      await request
      if (change === 'another attempt') client.by = { ...client.by }
      else client.room = {}
      release()
      await pending
      expect(client.hangUp).not.toHaveBeenCalled()
      expect(client.relay).not.toHaveBeenCalled()
      expect(client.moveTo).not.toHaveBeenCalled()
    })
  }
}

it('stays in a call that could not be ended for everyone, and says so', async () => {
  client.api.mockRejectedValueOnce(new Error('Hearth is not answering'))
  await expect(endForAll()).rejects.toThrow('Hearth is not answering')
  expect(client.hangUp).not.toHaveBeenCalled()
})

it('leaves a call that another host ended first', async () => {
  client.api.mockRejectedValueOnce(Object.assign(new Error('No call'), { code: 'talk_no_call' }))
  await endForAll()
  expect(client.hangUp).toHaveBeenCalledTimes(1)
})

it('keeps host actions working on the connection that requested them', async () => {
  client.api.mockResolvedValueOnce(ticket).mockResolvedValueOnce(relay).mockResolvedValueOnce({})
  await visit(1)
  expect(client.moveTo).toHaveBeenCalledExactlyOnceWith(ticket, 1)
  await broadcast('Break')
  expect(client.relay).toHaveBeenCalledExactlyOnceWith(relay.url, ['side'], 'hearth.say', expect.anything())
  await endForAll()
  expect(client.hangUp).toHaveBeenCalledTimes(1)
})

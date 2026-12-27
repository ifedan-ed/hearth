import { afterEach, expect, it, vi } from 'vitest'
import { reach } from './elsewhere'
import { remember, resumable } from './resume'

const r = { way: 'chat:1', call: 11, room: 1, video: true, mic: true, camera: false, at: Date.now() }
const page = (boot: object) => { document.body.innerHTML = `<script type="application/json" id="boot">${JSON.stringify(boot)}</script>` }

afterEach(() => { remember(null); vi.useRealTimers(); document.body.innerHTML = '' })

it('goes on where the page may reach the calls', async () => {
  page({ callServers: ['wss://calls.example.org'] })
  await reach('wss://calls.example.org', r, false)
  expect(resumable('chat:')).toBeNull()
})

it('does not load the page a second time', async () => {
  page({})
  await expect(reach('wss://calls.example.org', r, true)).rejects.toThrow('The call could not start')
  expect(resumable('chat:')).toBeNull()
})

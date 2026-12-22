import type { Schemas } from '../../api/client'
import { providers } from './providers'

// Keep the identity in the draft even after a refresh. A replacement
// account or server is a different choice, even with the same label.
export function conferenceValue(provider?: string, id?: string) {
  return provider ? `new:${provider}:${id ?? ''}` : ''
}

export function conferenceBinding(value: string) {
  const [action, name, id] = value.split(':')
  const provider = action === 'new' ? providers.find((p) => p.id === name)?.id : undefined
  return {
    conferenceProvider: provider,
    conferenceConnectionId: provider && id ? id : undefined,
  }
}

export type ConferenceList = Schemas['MeetingConnectionsOutputBody']
export type ConferenceChoice = { provider: string; value: string; label: string; disabled: boolean; email?: string }

// isServer: a service held on a server the organisation set up
// (BigBlueButton, Jitsi Meet), as opposed to a person's own account.
export function isServer(provider?: string) {
  return provider === 'bigbluebutton' || provider === 'jitsi'
}

export function conferenceChoices(list: ConferenceList): ConferenceChoice[] {
  const choices: ConferenceChoice[] = []
  // An older server may list connected accounts without accepting a
  // provider choice on event writes. Wait for explicit scheduling support.
  if (list.scheduling !== true) return choices
  for (const { id, name } of providers) {
    // A server the organisation runs: one pinned server, no account.
    if (isServer(id)) {
      if (id === 'bigbluebutton' ? list.bigbluebutton : list.jitsi) {
        const key = id === 'bigbluebutton' ? list.bigbluebuttonConnectionId : list.jitsiConnectionId
        const valid = /^[0-9a-f]{64}$/.test(key ?? '')
        choices.push({ provider: id, value: conferenceValue(id, key), label: valid ? name : name + ' (unavailable)', disabled: !valid })
      }
      continue
    }
    if (!list.available.includes(id)) continue
    const account = list.connections.find((c) => c.provider === id)
    const ready = account?.status === 'ready' && /^[a-zA-Z0-9_-]{43}$/.test(account.id)
    const detail = !account ? 'connect account' : account.status === 'reconnect' ? 'sign in'
      : account.status === 'checking' || account.status === 'refreshing' ? 'pending' : 'unavailable'
    choices.push({
      provider: id, value: conferenceValue(id, account?.id), disabled: !ready,
      label: ready ? name : `${name} (${detail})`, email: account?.email,
    })
  }
  return choices
}

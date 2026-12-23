// Only these meeting services can take an invitation out of Hearth.
// A newer provider unknown to this browser must not fall through to Talk.
export const providers = [
  { id: 'google_meet', name: 'Google Meet' },
  { id: 'zoom', name: 'Zoom' },
  { id: 'teams', name: 'Microsoft Teams' },
  { id: 'webex', name: 'Webex' },
  { id: 'bigbluebutton', name: 'BigBlueButton' },
  { id: 'jitsi', name: 'Jitsi Meet' },
] as const

// meetingPage is the address of a meeting's page (pim.MeetingPath): one
// held by another service has its own, which Hearth Talk's phone apps leave
// to the browser. The page answers at both.
export const meetingPage = (token: string, provider?: string) => `/${provider ? 'join' : 'meet'}/${encodeURIComponent(token)}`

export function providerName(id?: string) {
  return id === 'plugnmeet' ? 'plugNmeet' : providers.find((p) => p.id === id)?.name
}

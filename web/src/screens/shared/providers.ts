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

export function providerName(id?: string) {
  return id === 'plugnmeet' ? 'plugNmeet' : providers.find((p) => p.id === id)?.name
}

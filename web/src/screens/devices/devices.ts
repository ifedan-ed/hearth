// What the device screens share: how a device's system is named and
// drawn, and its times (the sync API counts microseconds since 1970).
import type { IconName } from '../../ui/icons'

const systems: Record<string, string> = { linux: 'Linux', macos: 'macOS', windows: 'Windows', ios: 'iOS', ipados: 'iPadOS', android: 'Android' }

export function systemName(platform: string): string {
  return systems[platform] ?? platform
}

export function systemIcon(platform: string): IconName {
  return platform === 'ios' || platform === 'ipados' || platform === 'android' ? 'device' : 'monitor'
}

// iso turns the API's microseconds into the ISO time lib/format reads.
export function iso(micros: number | null | undefined): string | null {
  return micros == null ? null : new Date(Math.floor(micros / 1000)).toISOString()
}

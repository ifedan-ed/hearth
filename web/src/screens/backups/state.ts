// Whether the server's nightly backups will run, as Administration,
// Backups says it. The page showed a green "Done" for a backup days old
// while nothing more would run (review 2026-12-15, B3): the state is
// said first, and a past run is drawn as history while it is off.
import type { Schemas } from '../../api/client'

type Overview = Schemas['Overview']

// What scheduleState reads of the page's data.
export type ScheduleInput = Pick<Overview, 'enabled'> & { settings: Pick<Overview['settings'], 'kind' | 'schedule'> }

// scheduleState: off on this server (BACKUP_RESTIC unset), no target to
// back up to, the schedule switched off, or on.
export function scheduleState(data: ScheduleInput): { on: boolean; label: string } {
  if (!data.enabled) return { on: false, label: 'Off on this server' }
  if (data.settings.kind === '') return { on: false, label: 'No target' }
  if (!data.settings.schedule) return { on: false, label: 'Off' }
  return { on: true, label: 'On' }
}

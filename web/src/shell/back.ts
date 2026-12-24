// The words on a Back button: the app it leads to (lib/router.tsx,
// goBack), or that of parent when nothing of Hearth's was before.
import { currentBoot } from '../lib/boot'
import { cameFrom } from '../lib/router'
import { useRegistry } from './registry'

export function useBackLabel(parent: string): string {
  const registry = useRegistry()
  const boot = currentBoot()
  const app = boot && registry.moduleFor((cameFrom() || parent).split('?')[0], boot)
  return app ? `Back to ${app.name}` : 'Back'
}

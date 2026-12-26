// ScopeChoices asks which occurrences of a series a change is for, in a
// dialog of Calendar's or of Meetings' (screens/meetings/RemoveMeeting).
import { Button } from '../../ui/ui'
import type { Scope } from './capi'
import './scope.css'

export function ScopeChoices({ following = true, disabled, done }: { following?: boolean; disabled?: boolean; done: (s: Scope) => void }) {
  return (
    <>
      <p>This event repeats. Which ones?</p>
      <div className="scope-choices">
        <Button disabled={disabled} onClick={() => done('this')} autoFocus>This event</Button>
        {following && <Button disabled={disabled} onClick={() => done('following')}>This and following</Button>}
        <Button disabled={disabled} onClick={() => done('all')}>All events</Button>
      </div>
    </>
  )
}

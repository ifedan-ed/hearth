// No mailbox yet: the first one is added right here.
import { Icon } from '../../ui/icons'
import { state } from './core/state'
import { AddAccount } from './AddAccount'

export function Connect() {
  return (
    <div className="mail-connect">
      <div className="mail-connect-card">
        <span className="mail-connect-icon"><Icon name="mail" size={28} /></span>
        <h1>Add a mailbox</h1>
        {state.error && <div className="error-text" role="alert">{state.error}</div>}
        <AddAccount />
      </div>
    </div>
  )
}

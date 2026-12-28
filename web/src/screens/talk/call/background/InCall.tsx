// The background's choices in a call, in the camera's menu (Devices.tsx's
// Menu). Entries like the menu's own, so its arrow keys and its styles
// (devices.css) reach them. A choice shows at once and the menu stays, so
// that several can be looked at. A phone has Background.tsx in its Devices.
import { Icon } from '../../../../ui/icons'
import { change } from './sending'
import { useBackground } from './useBackground'

export default function InCall() {
  const { now, kinds, own, pick, input, add, remove, problem } = useBackground(() => void change())
  return <>
    <hr />
    <div role="group" aria-label="Background">
      <div className="call-menu-head" aria-hidden="true">Background</div>
      {kinds.map(({ id, name }) => (
        <button key={name} type="button" role="menuitemradio" aria-checked={now === id} onClick={() => pick(id)}>
          <span className="call-menu-tick">{now === id && <Icon name="check" size={18} />}</span>
          <span className="call-menu-name">{name}</span>
        </button>
      ))}
      <button type="button" role="menuitem" onClick={add}><span className="call-menu-tick" />{own ? 'Change picture' : 'Add picture'}</button>
      {own && <button type="button" role="menuitem" onClick={remove}><span className="call-menu-tick" />Remove picture</button>}
      {input}
      {problem && <p className="call-menu-none" role="status">{problem}</p>}
    </div>
  </>
}

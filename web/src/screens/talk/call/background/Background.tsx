// Choosing what stands behind the person before a call (Ready.tsx): None,
// Blur, Hearth's drawn rooms and a picture of their own, each as a small
// picture. A chunk of its own; offered (choice.ts) says whether to show it.
import { useId } from 'react'
import { Icon } from '../../../../ui/icons'
import { Button } from '../../../../ui/ui'
import { useBackground } from './useBackground'
import './background.css'

export default function Background({ onChange }: { onChange: () => void }) {
  const { now, kinds, own, pick, input, add, remove, problem } = useBackground(onChange)
  const group = useId()
  return (
    <fieldset className="backgrounds">
      <legend>Background</legend>
      <div className="background-tiles">
        {kinds.map(({ id, name, url }) => (
          <label key={name} title={name}>
            <input type="radio" name={group} checked={now === id} onChange={() => pick(id)} />
            {url ? <img src={url} alt="" /> : <span className={`background-${id ?? 'none'}`}><Icon name="user" size={24} /></span>}
            <span className="background-name">{name}</span>
          </label>
        ))}
      </div>
      <div className="background-own">
        {input}
        <Button onClick={add}>{own ? 'Change picture' : 'Add picture'}</Button>
        {own && <Button onClick={remove}>Remove picture</Button>}
      </div>
      {problem && <p role="status">{problem}</p>}
    </fieldset>
  )
}

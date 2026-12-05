// What was changed in a form's answers' table in Tables that the form
// cannot follow (the server's Form.attention), shown on the Questions and
// Answers tabs.
import { Button } from '../../ui/ui'

// Attention lists what was changed in the answers' table that the form
// cannot follow (the server's attention), with Repair where the person
// can save the form, which makes or restores its columns.
export function Attention({ items, repair }: { items: string[]; repair?: () => void }) {
  if (items.length === 0) return null
  return (
    <section className="forms-attention" role="status" aria-label="Answers' table">
      <ul>{items.map((a) => <li key={a}>{a}</li>)}</ul>
      {repair && <Button onClick={repair}>Repair</Button>}
    </section>
  )
}

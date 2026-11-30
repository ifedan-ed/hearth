// The body of an edit_file proposal: the file's fields as the generic
// card shows them, and the difference drawn line by line (removed lines
// marked in red, added ones in green, the hunk heads muted),
// so the person reads what will change before confirming. The server
// sends the difference as text in the unified format
// (internal/textdiff); this view only colours it, so the card states
// nothing the server did not.
import type { ProposalViewProps } from './registry'
import './diff.css'

/** FileDiff is the edit proposal's body. */
export default function FileDiff({ action }: ProposalViewProps) {
  return (
    <dl className="cp-fields">
      {action.fields.map((f) => (
        <div key={f.label} className={f.label === 'Changes' ? 'cp-field cp-field-wide' : 'cp-field'}>
          <dt>{f.label}</dt>
          <dd>{f.label === 'Changes' ? <Diff text={f.value} /> : f.value}</dd>
        </div>
      ))}
    </dl>
  )
}

/** Diff draws unified-diff text, one row a line. */
function Diff({ text }: { text: string }) {
  const lines = text.replace(/\n$/, '').split('\n')
  return (
    <pre className="cp-diff" aria-label="Changes">
      {lines.map((l, i) => {
        const kind = l.startsWith('@@') ? 'hunk' : l[0] === '+' ? 'add' : l[0] === '-' ? 'del' : 'same'
        return (
          <span key={i} className={`cp-diff-${kind}`}>
            {kind === 'add' || kind === 'del' ? <span className="cp-diff-sign">{l[0]}</span> : null}
            {kind === 'add' || kind === 'del' ? l.slice(1) : l}
            {'\n'}
          </span>
        )
      })}
    </pre>
  )
}

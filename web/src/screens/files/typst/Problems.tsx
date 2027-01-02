import type { Diagnostic } from './protocol'

// Problems is the quiet list of the compiler's errors, each a jump to its
// line (when the person may edit).
export default function Problems({ list, main, onPick }: { list: Diagnostic[]; main: string; onPick?: (d: Diagnostic) => void }) {
  return (
    <ul className="ty-problems" aria-label="Errors">
      {list.slice(0, 20).map((d, i) => {
        const where = `${d.file === main ? '' : d.file + ' '}${d.line}:${d.column}`
        return (
          <li key={i}>
            {onPick && d.file === main
              ? <button onClick={() => onPick(d)}><span className="ty-where">{where}</span>{d.message}</button>
              : <span><span className="ty-where">{where}</span>{d.message}</span>}
          </li>
        )
      })}
    </ul>
  )
}

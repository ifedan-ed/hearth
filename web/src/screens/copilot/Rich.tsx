// The richer parts of an answer: code blocks with their language and a
// copy button, and formulas. Both are handed to the one Markdown
// renderer (ui/markdown, its code and math options), so an answer is
// still read and drawn by the same safe code as every other text.
import { lazy, Suspense, useState } from 'react'
import { IconButton } from '../../ui/ui'

const Formula = lazy(() => import('./math/Formula'))

/** CodeBlock is a fenced block: its language, a copy button, the code scrolling in its own box. */
export function CodeBlock({ lang, text }: { lang: string; text: string }) {
  const [done, setDone] = useState(false)
  const copy = () => {
    void navigator.clipboard?.writeText(text).then(() => {
      setDone(true)
      setTimeout(() => setDone(false), 1500)
    }, () => {})
  }
  return (
    <figure className="cp-code">
      <figcaption>
        <span>{lang || 'text'}</span>
        <IconButton icon={done ? 'check' : 'copy'} label={done ? 'Copied' : 'Copy code'} onClick={copy} />
      </figcaption>
      <pre><code className={lang ? 'language-' + lang : undefined}>{text}</code></pre>
    </figure>
  )
}

/** Maths is a formula; its TeX stands in while the drawing code loads. */
export function Maths({ tex, display }: { tex: string; display: boolean }) {
  const raw = <code className={display ? 'cp-math cp-math-block cp-math-raw' : 'cp-math cp-math-raw'}>{tex}</code>
  return <Suspense fallback={raw}><Formula tex={tex} display={display} /></Suspense>
}

// The resolvers the Markdown renderer takes (stable: made once).
export const code = (lang: string, text: string, key: string) => <CodeBlock key={key} lang={lang} text={text} />
export const math = (tex: string, display: boolean, key: string) => <Maths key={key} tex={tex} display={display} />

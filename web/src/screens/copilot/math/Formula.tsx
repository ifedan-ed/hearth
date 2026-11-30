// A formula in an answer, drawn as MathML by Temml (MIT): its own chunk,
// fetched the first time an answer holds maths, never with the panel or
// the screen. Temml builds the formula as DOM nodes (createElementNS),
// never an HTML string, so the page's Trusted Types and style rules hold;
// the browser draws MathML itself, so no fonts or layout script come
// with it. A formula Temml cannot read shows as its TeX, in red.
import { useLayoutEffect, useRef } from 'react'
import temml from 'temml'
import 'temml/dist/Temml-Local.css'

export default function Formula({ tex, display }: { tex: string; display: boolean }) {
  const box = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    if (box.current) temml.render(tex, box.current, { displayMode: display, throwOnError: false, annotate: true })
  }, [tex, display])
  return <span ref={box} className={display ? 'cp-math cp-math-block' : 'cp-math'} />
}

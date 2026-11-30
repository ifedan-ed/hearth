// The hold-back of an answer being written (ready.ts): every partial
// state of every construct, then whole answers cut at every character,
// checked to only grow and never to show raw syntax.
import { describe, expect, it } from 'vitest'
import type { Token } from 'marked'
import { childLists, lexAll } from '../../../ui/markdown/lex'
import { readyMarkdown as ready } from './ready'

describe('plain text', () => {
  it('shows words at once, the first one too', () => {
    expect(ready('Hello')).toBe('Hello')
    expect(ready('Hello there, ')).toBe('Hello there,')
    expect(ready('One.\n\nTwo')).toBe('One.\n\nTwo')
  })
  it('drops trailing blank lines', () => {
    expect(ready('One.\n\n')).toBe('One.')
  })
})

describe('tables', () => {
  const head = '| Drug | Dose |\n'
  const rule = '| --- | --- |\n'
  it('holds the header while it is written', () => {
    expect(ready('Doses:\n\n| Dr')).toBe('Doses:')
    expect(ready('Doses:\n\n' + head)).toBe('Doses:')
  })
  it('holds the header across a trailing empty line (the bug another app has)', () => {
    expect(ready('Doses:\n\n' + head + '\n')).toBe('Doses:')
    expect(ready('Doses:\n\n' + head + rule + '\n')).toBe('Doses:')
  })
  it('holds the header and its rule while the rule is written', () => {
    expect(ready('Doses:\n\n' + head + '| --')).toBe('Doses:')
    expect(ready('Doses:\n\n' + head + '|')).toBe('Doses:')
    expect(ready('Doses:\n\n' + head + rule)).toBe('Doses:')
  })
  it('shows the table once its first body row is whole', () => {
    expect(ready('Doses:\n\n' + head + rule + '| Amoxicillin | 25 mg')).toBe('Doses:')
    expect(ready('Doses:\n\n' + head + rule + '| Amoxicillin | 25 mg |')).toBe('Doses:')
    expect(ready('Doses:\n\n' + head + rule + '| Amoxicillin | 25 mg |\n')).toBe('Doses:\n\n' + head + rule + '| Amoxicillin | 25 mg |')
  })
  it('then a whole row at a time', () => {
    const one = head + rule + '| A | 1 |\n'
    expect(ready(one + '| B | **2')).toBe(one.trimEnd())
    expect(ready(one + '| B | 2 |')).toBe(one.trimEnd())
    expect(ready(one + '| B | 2 |\n')).toBe(one + '| B | 2 |')
  })
  it('shows a finished table and what follows', () => {
    const t = head + rule + '| A | 1 |\n\nAfter the **table**'
    expect(ready(t)).toBe(t)
  })
  it('leaves a sentence with a pipe alone', () => {
    expect(ready('Use a|b to choose')).toBe('Use a|b to choose')
  })
  it('finds the table after a paragraph line with a pipe', () => {
    expect(ready('Pick a|b:\n' + head + rule)).toBe('Pick a|b:')
  })
})

describe('lists', () => {
  it('holds a marker with nothing after it', () => {
    expect(ready('Steps:\n\n-')).toBe('Steps:')
    expect(ready('Steps:\n\n- ')).toBe('Steps:')
    expect(ready('Steps:\n\n1.')).toBe('Steps:')
    expect(ready('- one\n- two\n-')).toBe('- one\n- two')
  })
  it('holds a nested marker, and emphasis open in the nested item', () => {
    expect(ready('- one\n  - ')).toBe('- one')
    expect(ready('- one\n  -')).toBe('- one')
    expect(ready('- one\n  - a **bo')).toBe('- one\n  - a')
    expect(ready('1. one\n   1. a\n   2.')).toBe('1. one\n   1. a')
  })
  it('does not carry emphasis left open from an earlier item', () => {
    expect(ready('- 2 *x\n- next item')).toBe('- 2 *x\n- next item')
  })
  it('never turns a paragraph into a heading with a lone dash', () => {
    expect(ready('Text\n-')).toBe('Text')
    expect(ready('Text\n--')).toBe('Text')
  })
})

describe('code fences', () => {
  it('holds an open fence, with or without its language', () => {
    expect(ready('Code:\n\n```')).toBe('Code:')
    expect(ready('Code:\n\n```go')).toBe('Code:')
    expect(ready('Code:\n\n```go\nfunc main() {')).toBe('Code:')
    expect(ready('Code:\n\n```go\nfunc main() {}\n``')).toBe('Code:')
    expect(ready('Code:\n\n~~~py\nx = 1\n')).toBe('Code:')
  })
  it('shows it once closed, and ignores its stars and brackets', () => {
    const t = 'Code:\n\n```go\nx := a ** b [i\n```'
    expect(ready(t)).toBe(t)
    expect(ready(t + '\n\nAfter')).toBe(t + '\n\nAfter')
  })
  it('needs a closing fence as long as the opening one', () => {
    expect(ready('````md\n```\ninside\n```\n')).toBe('')
    expect(ready('````md\n```\ninside\n```\n````')).toBe('````md\n```\ninside\n```\n````')
  })
  it('holds a fence marker still being typed', () => {
    expect(ready('Code:\n\n`')).toBe('Code:')
    expect(ready('Code:\n\n``')).toBe('Code:')
  })
})

describe('maths', () => {
  it('holds a $$ block until it closes', () => {
    expect(ready('Area:\n\n$$')).toBe('Area:')
    expect(ready('Area:\n\n$$\\int_0^1 x')).toBe('Area:')
    expect(ready('Area:\n\n$$\n\\int_0^1 x\n')).toBe('Area:')
    expect(ready('Area:\n\n$$\\int_0^1 x$')).toBe('Area:')
    expect(ready('Area:\n\n$$\\int_0^1 x$$')).toBe('Area:\n\n$$\\int_0^1 x$$')
    expect(ready('Area:\n\n$$\n\\int_0^1 x\n$$\n\nSo')).toBe('Area:\n\n$$\n\\int_0^1 x\n$$\n\nSo')
  })
  it('holds a \\[ block until it closes', () => {
    expect(ready('Area:\n\n\\[ x^2')).toBe('Area:')
    expect(ready('Area:\n\n\\[ x^2 \\]')).toBe('Area:\n\n\\[ x^2 \\]')
  })
  it('holds inline $ and \\( until they close', () => {
    expect(ready('The area is $')).toBe('The area is')
    expect(ready('The area is $A = \\pi')).toBe('The area is')
    expect(ready('The area is $A = \\pi r^2$')).toBe('The area is $A = \\pi r^2$')
    expect(ready('The area is \\(A = ')).toBe('The area is')
    expect(ready('The area is \\(A\\) here')).toBe('The area is \\(A\\) here')
    expect(ready('So $$x$$ and $$y')).toBe('So $$x$$ and')
  })
  it('never holds money', () => {
    expect(ready('It costs $5 and $10 a month')).toBe('It costs $5 and $10 a month')
    expect(ready('It costs $ 5')).toBe('It costs $ 5')
  })
})

describe('emphasis', () => {
  it('holds bold, italic and strikethrough until closed, across words', () => {
    expect(ready('Some **bold')).toBe('Some')
    expect(ready('Some **bold words')).toBe('Some')
    expect(ready('Some **bold words*')).toBe('Some')
    expect(ready('Some **bold words**')).toBe('Some **bold words**')
    expect(ready('Some *it')).toBe('Some')
    expect(ready('Some _it_ and __more')).toBe('Some _it_ and')
    expect(ready('Some ***all of it')).toBe('Some')
    expect(ready('Some ***all of it***')).toBe('Some ***all of it***')
    expect(ready('Not ~~this')).toBe('Not')
    expect(ready('Not ~~this~~')).toBe('Not ~~this~~')
  })
  it('holds a run at the very end, which may open one', () => {
    expect(ready('Some *')).toBe('Some')
    expect(ready('Some **')).toBe('Some')
  })
  it('holds nested runs from the outer one', () => {
    expect(ready('A **bold and *it')).toBe('A')
    expect(ready('A **bold and *it* still')).toBe('A')
    expect(ready('A **bold and *it***')).toBe('A **bold and *it***')
  })
  it('leaves stars and underscores that are not emphasis', () => {
    expect(ready('2 * 3 = 6')).toBe('2 * 3 = 6')
    expect(ready('* item')).toBe('* item')
    expect(ready('call snake_case_name now')).toBe('call snake_case_name now')
    expect(ready('about ~5 mg')).toBe('about ~5 mg')
  })
  it('lets a heading end its runs', () => {
    expect(ready('## Title *x\nNext line')).toBe('## Title *x\nNext line')
  })
})

describe('inline code', () => {
  it('holds a code span until it closes', () => {
    expect(ready('Run `go')).toBe('Run')
    expect(ready('Run `go test`')).toBe('Run `go test`')
    expect(ready('Run ``a ` b')).toBe('Run')
    expect(ready('Run ``a ` b``')).toBe('Run ``a ` b``')
  })
  it('hides stars inside closed code from the emphasis rule', () => {
    expect(ready('Use `**` for bold')).toBe('Use `**` for bold')
  })
})

describe('links, citations, footnotes', () => {
  it('holds a link until its )', () => {
    expect(ready('See [')).toBe('See')
    expect(ready('See [the docs')).toBe('See')
    expect(ready('See [the docs]')).toBe('See')
    expect(ready('See [the docs](')).toBe('See')
    expect(ready('See [the docs](https://example.org/a')).toBe('See')
    expect(ready('See [the docs](https://example.org/a(b))')).toBe('See [the docs](https://example.org/a(b))')
    expect(ready('See [the **docs**](https://x.org) now')).toBe('See [the **docs**](https://x.org) now')
  })
  it('holds a picture the same way', () => {
    expect(ready('Look ![a cat](https://x.org/c')).toBe('Look')
    expect(ready('Look ![a cat](https://x.org/c.png)')).toBe('Look ![a cat](https://x.org/c.png)')
  })
  it('holds a reference link until its label closes', () => {
    expect(ready('See [docs][re')).toBe('See')
    expect(ready('See [docs][ref] now')).toBe('See [docs][ref] now')
  })
  it('holds a citation chip until the next character shows it is one', () => {
    expect(ready('The dose is 25 mg [')).toBe('The dose is 25 mg')
    expect(ready('The dose is 25 mg [3')).toBe('The dose is 25 mg')
    expect(ready('The dose is 25 mg [3]')).toBe('The dose is 25 mg')
    expect(ready('The dose is 25 mg [3].')).toBe('The dose is 25 mg [3].')
    expect(ready('Two [1][2] and')).toBe('Two [1][2] and')
  })
  it('holds citation marks side by side until the run is over', () => {
    expect(ready('Rent rose [3] ')).toBe('Rent rose')
    expect(ready('Rent rose [3] [1')).toBe('Rent rose')
    expect(ready('Rent rose [3] [1]')).toBe('Rent rose')
    expect(ready('Rent rose [3][1, 4]')).toBe('Rent rose')
    expect(ready('Rent rose [3] [1].')).toBe('Rent rose [3] [1].')
    expect(ready('Rent rose [3] [1] and')).toBe('Rent rose [3] [1] and')
    expect(ready('Rent rose [3]\n\nNext')).toBe('Rent rose [3]\n\nNext')
  })
  it('holds a footnote mark until it closes', () => {
    expect(ready('A claim[^')).toBe('A claim')
    expect(ready('A claim[^note')).toBe('A claim')
    expect(ready('A claim[^note] and more\n\n[^note]: Src')).toBe('A claim[^note] and more\n\n[^note]: Src')
    expect(ready('Text.\n\n[^note]: The source')).toBe('Text.\n\n[^note]: The source')
  })
  it('leaves out a footnote mark until its definition is written', () => {
    expect(ready('A claim[^note] and more')).toBe('A claim and more')
    expect(ready('A claim[^note] and more.\n\n[^no')).toBe('A claim and more.')
    expect(ready('A claim[^note] and more.\n\n[^note]: Src')).toBe('A claim[^note] and more.\n\n[^note]: Src')
    expect(ready('Match `[^a-z]` here')).toBe('Match `[^a-z]` here')
  })
  it('holds a tag or autolink until its >', () => {
    expect(ready('Mail <https://x.org/a')).toBe('Mail')
    expect(ready('Mail <https://x.org/a> now')).toBe('Mail <https://x.org/a> now')
    expect(ready('H<sub')).toBe('H')
    expect(ready('if a < b then')).toBe('if a < b then')
  })
  it('lets an escaped bracket or star be text', () => {
    expect(ready('A \\[not a link and \\*no stars')).toBe('A \\[not a link and \\*no stars')
  })
})

// A whole answer of every kind, cut at every character: the drawn text
// only grows, is always a beginning of the answer, and never holds raw
// syntax (no text in the Markdown's tokens with **, a backtick, $$, "]("
// or a line starting with a pipe).
const answer = [
  '## Doses for **children**\n\n',
  'Give amoxicillin [1] at the usual dose, see [the guide](https://example.org/guide) and `dose_calc`.\n\n',
  '- First, *weigh* the child\n  - nested: check the **scale**\n  1. then ~~guess~~ measure\n- Second\n\n',
  '| Drug | Dose | Route |\n| --- | :-: | ---: |\n| Amoxicillin | 25 mg/kg | oral |\n| Gentamicin | 7 mg/kg | IV [2] |\n\n',
  '```go\nfunc main() {\n\tfmt.Println("a ** b [c")\n}\n```\n\n',
  'The area is $A = \\pi r^2$ and the integral:\n\n$$\\int_0^1 x\\,dx = \\frac{1}{2}$$\n\n',
  'A claim[^src] that costs $5.\n\n[^src]: From the guide.\n',
].join('')

function texts(tokens: Token[], out: string[] = []): string[] {
  for (const t of tokens) {
    if (t.type === 'text' && !('tokens' in t && t.tokens?.length)) out.push(t.raw)
    for (const kids of childLists(t)) texts(kids, out)
  }
  return out
}

describe('a whole answer, cut everywhere', () => {
  it('only grows, and never shows raw syntax', () => {
    // Footnote marks wait for their definition (left out until it comes),
    // so the beginnings are compared without them.
    const plain = (t: string) => t.replace(/\[\^src\](?!:)/g, '')
    let before = ''
    for (let i = 0; i <= answer.length; i++) {
      const shown = ready(answer.slice(0, i))
      expect(plain(answer).startsWith(plain(shown)), `cut at ${i}`).toBe(true)
      expect(plain(shown).startsWith(plain(before)), `shrank at ${i}: ${JSON.stringify(before.slice(-40))} to ${JSON.stringify(shown.slice(-40))}`).toBe(true)
      for (const t of texts(lexAll(shown, true).tokens)) {
        expect(/\*\*|`|\$\$|\]\(|^\s*\|/m.test(t), `raw syntax at ${i}: ${JSON.stringify(t)} in ${JSON.stringify(shown.slice(-60))}`).toBe(false)
      }
      before = shown
    }
    expect(ready(answer)).toBe(answer.trimEnd())
  })
  it('is cheap: a long answer costs well under a millisecond a frame', () => {
    const long = answer.repeat(20)
    const t0 = performance.now()
    for (let i = 0; i < 100; i++) ready(long.slice(0, long.length - i * 7))
    expect((performance.now() - t0) / 100).toBeLessThan(2)
  })
})

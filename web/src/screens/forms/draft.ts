// A form being edited, as data: what is sent to the server while someone
// is still typing (forSave), rules kept in step with the questions they
// name (cleanRules, chosenAs). Two people's changes laid together are
// merge.ts. No React: tested in draft.test.ts.
import { opsOf, otherChoice, type Body, type Form, type Question, type Rule } from './fapi'

export type Draft = { title: string; description: string; body: Body }

export const draftOf = (f: Form): Draft => ({ title: f.title, description: f.description, body: f.body })

// tidy leaves the empty and repeated names out of a list, or gives first
// when none is left.
function tidy(xs: string[] | undefined, first: string) {
  if (!xs) return xs
  const seen = new Set<string>()
  const out = xs.map((x) => x.trim()).filter((x) => x !== '' && !seen.has(x.toLowerCase()) && !!seen.add(x.toLowerCase()))
  return out.length ? out : [first]
}

// forSave is the draft as the server takes it while someone is still
// typing: an empty title, form or question, is saved as "Untitled"; empty
// and repeated choices and rows are left out (the editor keeps them), a
// ranking keeps two items at least, and an answer key keeps only the
// choices still there. The choices a rule or a key names are trimmed with
// them: a space at a choice's end took its rule away.
export function forSave(d: Draft): Draft {
  const rule = (r: Rule | undefined, lists: Map<string, string[]>) => r && {
    ...r, conditions: r.conditions.map((c) => {
      const named = c.value !== undefined && lists.get(c.question)?.includes(c.value)
      return named ? { ...c, value: c.value!.trim() } : c
    }),
  }
  const lists = new Map(d.body.sections.flatMap((s) => s.questions.map((q) => [q.id, q.choices ?? []] as const)))
  const question = (q: Question): Question => {
    let choices = tidy(q.choices, q.kind === 'ranking' ? 'Item 1' : 'Option 1')
    if (q.kind === 'ranking' && choices && choices.length < 2) choices = [...choices, choices[0] === 'Item 2' ? 'Item 1' : 'Item 2']
    const named = q.kind === 'single' || q.kind === 'dropdown' || q.kind === 'multiple'
    const key = q.correct?.map((c) => c.trim()).filter((c) => (named ? choices?.includes(c) : c !== ''))
    return {
      ...q, title: q.title.trim() || 'Untitled question', choices, rows: tidy(q.rows, 'Row 1'),
      correct: key?.length ? [...new Set(key)] : undefined, showIf: rule(q.showIf, lists),
    }
  }
  const body = { sections: d.body.sections.map((s) => ({ ...s, showIf: rule(s.showIf, lists), questions: s.questions.map(question) })) }
  return { title: d.title.trim() || 'Untitled form', description: d.description, body: cleanRules(body) }
}

// withColumns copies the columns the server gave each question into the
// draft's questions of the same id.
export function withColumns(draft: Body, saved: Body): Body {
  const cols = new Map(saved.sections.flatMap((s) => s.questions.map((q) => [q.id, q.columns] as const)))
  const same = (a?: number[], b?: number[]) => (a ?? []).join() === (b ?? []).join()
  return { sections: draft.sections.map((s) => ({ ...s, questions: s.questions.map((q) => (cols.has(q.id) && !same(q.columns, cols.get(q.id)) ? { ...q, columns: cols.get(q.id) } : q)) })) }
}

// cleanRules drops the conditions a change left wrong: on a question no
// longer before the rule, or a test its kind no longer takes, so a moved
// or retyped question never makes the form refuse to save. What it does
// not change stays the same object, so its card is not drawn again.
export function cleanRules(body: Body): Body {
  const seen = new Map<string, Question>()
  const fix = (r: Rule | undefined): Rule | undefined => {
    if (!r) return r
    const kept = r.conditions.filter((c) => {
      const q = seen.get(c.question)
      if (!q || !opsOf(q.kind).some((o) => o.op === c.op)) return false
      // A choice compared with must still be one of the question's.
      const named = (c.op === 'is' || c.op === 'not' || c.op === 'contains') && q.kind !== 'grid' && q.choices
      return !named || q.choices!.includes(c.value ?? '') || (!!q.other && c.value === otherChoice)
    })
    return kept.length === r.conditions.length ? r : kept.length ? { ...r, conditions: kept } : undefined
  }
  return {
    sections: body.sections.map((s, si) => {
      const showIf = si === 0 ? undefined : fix(s.showIf)
      const questions = s.questions.map((q) => {
        const rule = fix(q.showIf)
        const out = rule === q.showIf ? q : { ...q, showIf: rule }
        seen.set(q.id, q)
        return out
      })
      return { ...s, showIf, questions }
    }),
  }
}

/** How many conditions a body's rules have: fewer after a change means a rule went with it. */
export const conditions = (b: Body) =>
  b.sections.reduce((n, s) => s.questions.reduce((m, q) => m + (q.showIf?.conditions.length ?? 0), n + (s.showIf?.conditions.length ?? 0)), 0)

// Naming is a choice being typed over (one input, from its first
// keystroke): the conditions that name it, by the id of the question or
// section they are on and their place, and its places in the answer key.
// Kept from the first keystroke, so a rule stays with its choice even
// while the choice reads the same as another.
export type Naming = { question: string; choice: number; rules: Set<string>; key: number[] }

export function namingOf(b: Body, question: string, choice: number): Naming {
  const q = b.sections.flatMap((s) => s.questions).find((x) => x.id === question)
  const was = q?.choices?.[choice]
  const rules = new Set<string>()
  const look = (id: string, r?: Rule) => r?.conditions.forEach((c, i) => { if (c.question === question && c.value === was) rules.add(`${id} ${i}`) })
  b.sections.forEach((s) => { look(s.id, s.showIf); s.questions.forEach((x) => look(x.id, x.showIf)) })
  return { question, choice, rules, key: (q?.correct ?? []).flatMap((c, i) => (c === was ? [i] : [])) }
}

// chosenAs gives the rules and the answer key that name the choice being
// typed over its text as it is now.
export function chosenAs(b: Body, n: Naming): Body {
  const text = b.sections.flatMap((s) => s.questions).find((q) => q.id === n.question)?.choices?.[n.choice] ?? ''
  const rule = (id: string, r?: Rule) =>
    r && r.conditions.some((_, i) => n.rules.has(`${id} ${i}`)) ? { ...r, conditions: r.conditions.map((c, i) => (n.rules.has(`${id} ${i}`) ? { ...c, value: text } : c)) } : r
  return {
    sections: b.sections.map((s) => ({
      ...s, showIf: rule(s.id, s.showIf), questions: s.questions.map((q) => {
        const showIf = rule(q.id, q.showIf)
        const correct = q.id === n.question && n.key.length ? q.correct?.map((c, i) => (n.key.includes(i) ? text : c)) : q.correct
        return showIf === q.showIf && correct === q.correct ? q : { ...q, showIf, correct }
      }),
    })),
  }
}

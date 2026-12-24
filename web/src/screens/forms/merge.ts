// Two people's changes to one form laid together (useDraft's save over a
// version someone else saved, and Undo). In the parts' chunk (parts.ts):
// neither is needed to draw a form. Tested in draft.test.ts.
import { cleanRules, forSave, type Draft } from './draft'
import type { Body, Question, Section } from './fapi'

// What a question or section says, whatever the order of its fields: for
// telling whether someone changed it.
const said = (x: object) => JSON.stringify(Object.entries(x)
  .filter(([k, v]) => k !== 'columns' && k !== 'questions' && v !== undefined && v !== '' && v !== false).sort(([a], [b]) => (a < b ? -1 : 1)))

/** Whether two forms say the same, whatever the order of their fields. */
export const alike = (a: Draft, b: Draft) => {
  const all = (d: Draft) => JSON.stringify([d.title, d.description, d.body.sections.map((s) => [said(s), s.questions.map(said)])])
  return all(forSave(a)) === all(forSave(b))
}

// placeAfter puts an item after the one it followed (first when there is
// none), or at the end when that one is gone.
function placeAfter<T extends { id: string }>(list: T[], item: T, before: string | undefined) {
  const at = before === undefined ? 0 : list.findIndex((x) => x.id === before) + 1 || list.length
  list.splice(at, 0, item)
}

// merge lays two changes of the same form (base) together: mine and
// theirs, each question, section and text taken from whoever changed it,
// mine when both did. A question they added, moved or removed is added,
// moved or removed in mine. Two people's saves meet so, and so does Undo:
// base the form after the removal, mine the form now, theirs the form
// before it.
export function merge(base: Draft, mine: Draft, theirs: Draft): Draft {
  // Compared as they are sent: a space still being typed is no change.
  const [b, m] = [forSave(base), forSave(mine)]
  const [bq, mq, tq] = [placesOf(b.body), placesOf(m.body), placesOf(theirs.body)]
  const heads = (x: Body) => new Map(x.sections.map((s): [string, Section] => [s.id, s]))
  const [bs, ms, ts] = [heads(b.body), heads(m.body), heads(theirs.body)]
  const pick = <T extends object>(was: T | undefined, now: T | undefined, raw: T, other: T | undefined) =>
    (other && was && now && said(was) === said(now) ? other : raw)
  // Mine, without what they removed, each part as whoever changed it left it.
  const kept = new Map(mine.body.sections.flatMap((s) => s.questions).filter((q) => !bq.has(q.id) || tq.has(q.id))
    .map((q): [string, Question] => [q.id, pick(bq.get(q.id)?.q, mq.get(q.id)?.q, q, tq.get(q.id)?.q)]))
  const out = mine.body.sections
    .filter((s, i) => i === 0 || ts.has(s.id) || !bs.has(s.id) || s.questions.some((q) => !bq.has(q.id)))
    .map((s) => ({ ...pick(bs.get(s.id), ms.get(s.id), s, ts.get(s.id)), questions: s.questions.flatMap((q) => kept.get(q.id) ?? []) }))
  theirs.body.sections.forEach((s, i) => {
    if (!bs.has(s.id) && !ms.has(s.id)) placeAfter(out, { ...s, questions: [] }, theirs.body.sections[i - 1]?.id)
  })
  // Their new questions, and those they moved and I did not.
  const order = (x: Body) => x.sections.map((s) => s.questions.map((q) => q.id).join()).join(';')
  const sameOrder = order(b.body) === order(m.body)
  for (const [id, p] of tq) {
    const was = bq.get(id), now = mq.get(id)
    if (was ? !now || !(sameOrder || (p.section !== was.section && now.section === was.section)) : now) continue
    for (const s of out) s.questions = s.questions.filter((x) => x.id !== id)
    placeAfter((out.find((s) => s.id === p.section) ?? out[out.length - 1]).questions, kept.get(id) ?? p.q, p.after)
  }
  return {
    title: b.title === m.title ? theirs.title : mine.title,
    description: b.description === m.description ? theirs.description : mine.description,
    body: cleanRules({ sections: out }),
  }
}

// Where each question of a body stands.
type Placed = { q: Question; section: string; after?: string }
const placesOf = (b: Body) => new Map(b.sections.flatMap((s) => s.questions.map((q, i): [string, Placed] => [q.id, { q, section: s.id, after: s.questions[i - 1]?.id }])))

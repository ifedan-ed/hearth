// The form being edited, as data: rules and the answer key follow a
// choice as it is typed, nothing typed keeps a form from being saved, and
// two people's changes meet without either being lost (merge, also Undo).
import { describe, expect, it } from 'vitest'
import { chosenAs, cleanRules, conditions, forSave, namingOf, withColumns, type Draft } from './draft'
import { merge } from './merge'
import type { Question, Section } from './fapi'

const q = (id: string, more: Partial<Question> = {}): Question => ({ id, kind: 'short', title: id, ...more })
const draft = (...sections: Question[][]): Draft => ({
  title: 'T', description: '', body: { sections: sections.map((questions, i): Section => ({ id: `s${i + 1}`, title: i ? `S${i + 1}` : '', questions })) },
})
const come = q('come', { kind: 'single', choices: ['Yes', 'No'], correct: ['Yes'] })
const only = (value: string) => ({ match: 'all' as const, conditions: [{ question: 'come', op: 'is' as const, value }] })
const order = (d: Draft) => d.body.sections.map((s) => s.questions.map((x) => x.id))

describe('forSave', () => {
  it('trims a choice together with the rule and the key that name it', () => {
    const d = draft([{ ...come, choices: ['Yes ', 'No', '', 'no'], correct: ['Yes '] }, q('n', { showIf: only('Yes ') })])
    const [a, b] = forSave(d).body.sections[0].questions
    expect(a.choices).toEqual(['Yes', 'No'])
    expect(a.correct).toEqual(['Yes'])
    expect(b.showIf).toEqual(only('Yes'))
  })
})

describe('a grid’s columns', () => {
  const grid = (rows: string[], columns: number[]) => draft([q('g', { kind: 'grid', rows, columns, choices: ['Meat'] })])
  const of = (d: Draft) => d.body.sections[0].questions[0]
  it('leave out the column of a row left out, and no other', () => {
    const sent = of(forSave(grid(['Lunch', '', 'Dinner', 'lunch ', 'Supper'], [1, 2, 3, 0, 5])))
    expect([sent.rows, sent.columns]).toEqual([['Lunch', 'Dinner', 'Supper'], [1, 3, 5]])
  })
  it('come back to the rows they were made for', () => {
    // A row emptied for now keeps its own; one put in meanwhile has none yet.
    const mine = grid(['Later', 'Breakfast', 'Lunch', '', 'Dinner'], [0, 0, 1, 2, 3])
    const saved = grid(['Breakfast', 'Lunch', 'Dinner'], [9, 1, 3])
    expect(withColumns(mine.body, saved.body).sections[0].questions[0].columns).toEqual([0, 9, 1, 2, 3])
  })
})

describe('a choice typed over', () => {
  it('takes its rule and its key along, also past the text of another choice', () => {
    let b = draft([come, q('a', { showIf: only('Yes') }), q('z', { showIf: only('No') })]).body
    const n = namingOf(b, 'come', 0)
    for (const text of ['Y', '', 'N', 'No', 'No ', 'No thanks']) {
      b = chosenAs({ sections: b.sections.map((s) => ({ ...s, questions: s.questions.map((x) => (x.id === 'come' ? { ...x, choices: [text, 'No'] } : x)) })) }, n)
      b = cleanRules(b)
    }
    const [c, a, z] = b.sections[0].questions
    expect(c.correct).toEqual(['No thanks'])
    expect(a.showIf).toEqual(only('No thanks'))
    expect(z.showIf).toEqual(only('No'))
  })
  it('a rule whose choice is taken out goes', () => {
    const before = draft([come, q('a', { showIf: only('Yes') })]).body
    const after = cleanRules({ sections: [{ ...before.sections[0], questions: [{ ...come, choices: ['No'] }, before.sections[0].questions[1]] }] })
    expect([conditions(before), conditions(after)]).toEqual([1, 0])
  })
})

describe('merge', () => {
  const base = draft([q('a'), q('b')], [q('c')])
  it('keeps both people’s texts, mine where both wrote', () => {
    const mine = { ...draft([q('a', { title: 'mine' }), q('b')], [q('c', { title: 'mine' })]), description: 'mine' }
    const theirs = { ...draft([q('a'), q('b', { title: 'theirs' })], [q('c', { title: 'theirs' })]), title: 'theirs' }
    const out = merge(base, mine, theirs)
    expect([out.title, out.description]).toEqual(['theirs', 'mine'])
    expect(out.body.sections.flatMap((s) => s.questions.map((x) => x.title))).toEqual(['mine', 'theirs', 'mine'])
  })
  it('takes in what they added, moved and removed beside mine', () => {
    expect(order(merge(base, draft([q('a'), q('x'), q('b')], [q('c')]), draft([q('a'), q('b')], [q('y'), q('c')])))).toEqual([['a', 'x', 'b'], ['y', 'c']])
    expect(order(merge(base, base, draft([q('b'), q('a')], [q('c')])))).toEqual([['b', 'a'], ['c']])
    expect(order(merge(base, draft([q('x'), q('a'), q('b')], [q('c')]), draft([q('a')], [q('c')])))).toEqual([['x', 'a'], ['c']])
    expect(order(merge(base, draft([q('b')], [q('c')]), draft([q('a', { title: 'new' }), q('b')], [q('c')])))).toEqual([['b'], ['c']])
  })
  it('undoes a removal and keeps what was typed since', () => {
    const before = draft([come, q('a', { showIf: only('Yes') })], [q('c')])
    const after = { ...before, body: cleanRules({ sections: [{ ...before.body.sections[0], questions: [before.body.sections[0].questions[1]] }, before.body.sections[1]] }) }
    const now = { ...after, title: 'typed since' }
    const out = merge(after, now, before)
    expect(out.title).toBe('typed since')
    expect(order(out)).toEqual([['come', 'a'], ['c']])
    expect(out.body.sections[0].questions[1].showIf).toEqual(only('Yes'))
  })
  it('puts back a section taken out, with its questions', () => {
    const after = draft([q('a'), q('b'), q('c')])
    expect(order(merge(after, after, base))).toEqual([['a', 'b'], ['c']])
    expect(merge(after, after, base).body.sections[1].title).toBe('S2')
    // A question typed in one they took away keeps it.
    const mine = draft([q('a'), q('b')], [q('c', { title: 'mine' })])
    const out = merge(base, mine, after)
    expect(order(out)).toEqual([['a', 'b', 'c']])
    expect(out.body.sections[0].questions[2].title).toBe('mine')
  })
})

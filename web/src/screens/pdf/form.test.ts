// Prepare form's logic (form.ts): where fields go, their names, and the
// edits that place, move, duplicate and align them.
import { describe, expect, it } from 'vitest'
import { addOps, alignOps, deleteOps, duplicateOps, kindFromField, moveOps, nameFor, nextValue, nudged, placed, proposalOps, rulesOps, unique, widgetsOf, type FormField } from './form'

const text = (name: string, rect: [number, number, number, number], more: Partial<FormField> = {}): FormField => ({ name, type: 'text', page: 1, rect, ...more })

describe('placed', () => {
  it('centres a click in the kind\'s size and keeps it on the page', () => {
    expect(placed([200, 300, 200, 300], 'text', 612, 792)).toEqual([110, 289, 290, 311])
    expect(placed([5, 5, 5, 5], 'checkbox', 612, 792)).toEqual([0, 0, 14, 14])
    expect(placed([611, 791, 611, 791], 'signature', 612, 792)).toEqual([432, 752, 612, 792])
  })
  it('keeps a dragged box as it is', () => {
    expect(placed([10, 20, 110, 40], 'text', 612, 792)).toEqual([10, 20, 110, 40])
  })
})

describe('names', () => {
  it('numbers a taken name and drops periods', () => {
    expect(unique('City', ['City', 'City 2'])).toBe('City 3')
    expect(unique('a.b', [])).toBe('a b')
    expect(unique('', [])).toBe('Field 1')
  })
  it('names from the label, else the kind; initials and date signed keep their word', () => {
    expect(nameFor('text', 'Full name', [])).toBe('Full name')
    expect(nameFor('text', '', ['Text'])).toBe('Text 2')
    expect(nameFor('initials', 'Tenant', [])).toBe('Initials Tenant')
    expect(nameFor('datesigned', '', [])).toBe('Date signed')
    expect(nameFor('datesigned', 'Date signed', [])).toBe('Date signed')
  })
  it('reads the kind back from a listed field', () => {
    expect(kindFromField({ ...text('Initials 1', [0, 0, 1, 1]), type: 'signature' })).toBe('initials')
    expect(kindFromField(text('Date signed 2', [0, 0, 1, 1]))).toBe('datesigned')
    expect(kindFromField({ ...text('Colour', [0, 0, 1, 1]), type: 'combo' })).toBe('combo')
  })
})

describe('radio buttons', () => {
  const group: FormField = {
    name: 'Size', type: 'radio', page: 1, rect: [10, 10, 24, 24], export_values: ['Choice 1', 'Choice 2'],
    widgets: [{ page: 1, rect: [10, 10, 24, 24] }, { page: 1, rect: [30, 10, 44, 24] }],
  }
  it('gives each button of a group its own value', () => {
    expect(nextValue(['Choice 1', 'Choice 2'])).toBe('Choice 3')
    expect(nextValue(['S', 'L'])).toBe('Choice 3')
    expect(addOps('radio', 1, [50, 10, 64, 24], 'Size', { name: 'Size', values: group.export_values! })).toEqual([
      { op: 'add_field', page: 1, type: 'radio', rect: [50, 10, 64, 24], group: 'Size', export: 'Choice 3' },
    ])
  })
  it('moves one button of a group by taking it out and putting it back with its value', () => {
    expect(widgetsOf(group)).toHaveLength(2)
    expect(moveOps(group, 1, [30, 40, 44, 54])).toEqual([
      { op: 'delete_field', field: 'Size', widget: 2 },
      { op: 'add_field', page: 1, type: 'radio', rect: [30, 40, 44, 54], group: 'Size', export: 'Choice 2' },
    ])
    expect(deleteOps(group, 0)).toEqual([{ op: 'delete_field', field: 'Size', widget: 1 }])
  })
  it('moves a field of one place by its rect', () => {
    expect(moveOps(text('City', [0, 0, 100, 20]), 0, [5, 5, 105, 25])).toEqual([{ op: 'field_props', field: 'City', rect: [5, 5, 105, 25] }])
    expect(deleteOps(text('City', [0, 0, 100, 20]), 0)).toEqual([{ op: 'delete_field', field: 'City' }])
  })
})

describe('duplicate and align', () => {
  it('duplicates below, required kept, under a new name', () => {
    const d = duplicateOps(text('City', [100, 100, 280, 122], { required: true }), ['City'], 792)
    expect(d.name).toBe('City 2')
    expect(d.ops).toEqual([
      { op: 'add_field', page: 1, type: 'text', rect: [100, 128, 280, 150], name: 'City 2' },
      { op: 'field_props', field: 'City 2', required: true },
    ])
    // No room below: beside it.
    expect(duplicateOps(text('Foot', [100, 780, 200, 790]), [], 792).ops[0].rect).toEqual([206, 780, 306, 790])
  })
  it('aligns to the first field, as one edit, leaving fields already in line', () => {
    const fs = [text('A', [100, 100, 200, 120]), text('B', [130, 150, 250, 170]), text('C', [100, 200, 200, 220])]
    expect(alignOps(fs, 'left')).toEqual([{ op: 'field_props', field: 'B', rect: [100, 150, 220, 170] }])
    expect(alignOps(fs, 'size')).toEqual([{ op: 'field_props', field: 'B', rect: [130, 150, 230, 170] }])
    expect(alignOps(fs.slice(0, 1), 'top')).toEqual([])
  })
  it('nudges within the page', () => {
    expect(nudged([0, 0, 10, 10], -5, 3, 100, 100)).toEqual([0, 3, 10, 13])
  })
})

describe('proposals', () => {
  it('adds the kept proposals by kind with names that do not clash', () => {
    expect(proposalOps([
      { kind: 'text', page: 1, rect: [1, 2, 3, 4], name: 'Name' },
      { kind: 'text', page: 1, rect: [1, 6, 3, 8], name: 'Name' },
      { kind: 'checkbox', page: 1, rect: [1, 9, 11, 19], name: '' },
      { kind: 'date', page: 2, rect: [1, 2, 60, 20], name: '' },
    ], ['Check box'])).toEqual([
      { op: 'add_field', page: 1, type: 'text', rect: [1, 2, 3, 4], name: 'Name' },
      { op: 'add_field', page: 1, type: 'text', rect: [1, 6, 3, 8], name: 'Name 2' },
      { op: 'add_field', page: 1, type: 'checkbox', rect: [1, 9, 11, 19], name: 'Check box 2' },
      { op: 'add_field', page: 2, type: 'date', rect: [1, 2, 60, 20], name: 'Date signed' },
    ])
  })
})

describe('rules', () => {
  it('are one field_rules edit, keeping Required as the field has it', () => {
    const f = text('Age', [0, 0, 100, 20], { required: true })
    expect(rulesOps(f, { kind: 'number', min: 18 } as never)).toEqual([{ op: 'field_rules', field: 'Age', rules: { kind: 'number', min: 18, required: true } }])
  })
  it('go with a duplicate, a custom script stays behind', () => {
    const ruled = text('Mail', [0, 0, 100, 20], { rules: { kind: 'email', maxChars: 40, required: true } })
    expect(duplicateOps(ruled, ['Mail'], 792).ops[1]).toEqual({ op: 'field_rules', field: 'Mail 2', rules: { kind: 'email', maxChars: 40, required: true } })
    const custom = text('Own', [0, 0, 100, 20], { required: true, rules: { kind: 'text', custom: true, required: true } })
    expect(duplicateOps(custom, ['Own'], 792).ops[1]).toEqual({ op: 'field_props', field: 'Own 2', required: true })
  })
})

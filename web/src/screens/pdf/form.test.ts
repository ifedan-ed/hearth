// Prepare form's logic (form.ts): where fields go, their names, and the
// edits that place, move, duplicate and align them.
import { describe, expect, it } from 'vitest'
import { addOps, alignOps, deleteOps, duplicateOps, freeBox, hiddenValues, kindFromField, moveOps, nameFor, nextValue, nudged, placed, proposalOps, rulesOps, unique, widgetsOf, type FormField } from './form'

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

describe('automatic field placement', () => {
  it('keeps a clear centre and stacks the new fields below those already there', () => {
    const fields = [text('Other page', [0, 0, 612, 792], { page: 2 })]
    expect(freeBox([216, 260, 396, 300], 1, fields, 612, 792)).toEqual([216, 260, 396, 300])
    fields.push(text('Drop-down', [230, 269, 370, 291]))
    expect(freeBox([216, 260, 396, 300], 1, fields, 612, 792)).toEqual([216, 297, 396, 337])
    fields.push(text('Signature', [216, 297, 396, 337]))
    expect(freeBox([276, 265, 336, 295], 1, fields.reverse(), 612, 792)).toEqual([276, 343, 336, 373])
  })
  it('finds a pocket off both axes, including beside overlapping fields', () => {
    const fields = [text('Left', [0, 0, 40, 100]), text('Top', [25, 0, 100, 75]), text('Middle', [30, 20, 60, 100])]
    expect(freeBox([30, 10, 64, 29], 1, fields, 100, 100)).toEqual([66, 81, 100, 100])
    expect(freeBox([30, 10, 65, 29], 1, fields, 100, 100)).toBeNull()
  })
  it('does not place outside a small page or on a page already full', () => {
    expect(freeBox([0, 0, 180, 22], 1, [], 150, 100)).toBeNull()
    expect(freeBox([5, 5, 20, 20], 1, [text('Whole page', [0, 0, 100, 100])], 100, 100)).toBeNull()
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
  it('moves one place of a field shown in several, a button of its group', () => {
    expect(widgetsOf(group)).toHaveLength(2)
    expect(moveOps(group, 1, [30, 40, 44, 54])).toEqual([{ op: 'field_props', field: 'Size', rect: [30, 40, 44, 54], widget: 2 }])
    expect(deleteOps(group, 0)).toEqual([{ op: 'delete_field', field: 'Size', widget: 1 }])
  })
  it('counts a place without a box, as the engine does', () => {
    const f: FormField = { ...group, widgets: [{ page: 1, rect: null }, ...group.widgets!] }
    expect(moveOps(f, 0, [30, 40, 44, 54])).toEqual([{ op: 'field_props', field: 'Size', rect: [30, 40, 44, 54], widget: 2 }])
    expect(deleteOps(f, 1)).toEqual([{ op: 'delete_field', field: 'Size', widget: 3 }])
    expect(deleteOps({ ...f, widgets: f.widgets!.slice(0, 2) }, 0)).toEqual([{ op: 'delete_field', field: 'Size', widget: 2 }])
  })
  it('copies the selected button on its page clear of the rest of the group', () => {
    const across: FormField = { ...group, export_values: ['Choice 1', 'Choice 2', 'Choice 3'],
      widgets: [{ page: 1, rect: group.rect }, { page: 2, rect: [20, 10, 34, 24] }, { page: 2, rect: [20, 30, 34, 44] }] }
    expect(duplicateOps(across, 1, [across], 100, 100)?.ops).toEqual([
      { op: 'add_field', page: 2, type: 'radio', rect: [20, 50, 34, 64], group: 'Size', export: 'Choice 4' },
    ])
  })
  it('moves a field of one place by its rect', () => {
    expect(moveOps(text('City', [0, 0, 100, 20]), 0, [5, 5, 105, 25])).toEqual([{ op: 'field_props', field: 'City', rect: [5, 5, 105, 25] }])
    expect(deleteOps(text('City', [0, 0, 100, 20]), 0)).toEqual([{ op: 'delete_field', field: 'City' }])
  })
})

describe('duplicate and align', () => {
  it('duplicates below, required kept, under a new name', () => {
    const city = text('City', [100, 100, 280, 122], { required: true })
    const d = duplicateOps(city, 0, [city], 612, 792)!
    expect(d.name).toBe('City 2')
    expect(d.ops).toEqual([
      { op: 'add_field', page: 1, type: 'text', rect: [100, 128, 280, 150], name: 'City 2' },
      { op: 'field_props', field: 'City 2', required: true },
    ])
    // No room below: beside it.
    const foot = text('Foot', [100, 780, 200, 790])
    expect(duplicateOps(foot, 0, [foot], 612, 792)?.ops[0].rect).toEqual([206, 780, 306, 790])
  })
  it('fits a copy at the bottom right and refuses one that cannot fit', () => {
    const foot = text('Foot', [512, 770, 612, 792])
    expect(duplicateOps(foot, 0, [foot], 612, 792)?.ops[0].rect).toEqual([512, 742, 612, 764])
    const full = text('Large', [0, 0, 400, 500])
    expect(duplicateOps(full, 0, [full], 612, 792)).toBeNull()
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
    expect(duplicateOps(ruled, 0, [ruled], 612, 792)?.ops[1]).toEqual({ op: 'field_rules', field: 'Mail 2', rules: { kind: 'email', maxChars: 40, required: true } })
    const custom = text('Own', [0, 0, 100, 20], { required: true, rules: { kind: 'text', custom: true, required: true } })
    expect(duplicateOps(custom, 0, [custom], 612, 792)?.ops[1]).toEqual({ op: 'field_props', field: 'Own 2', required: true })
  })
})

it('knows a drop-down whose choices hand on other values than they show', () => {
  const country = text('Country', [0, 0, 10, 10], { type: 'combo' })
  expect(hiddenValues({ ...country, options: [{ value: 'DE', label: 'Germany' }, 'France'] })).toBe(true)
  expect(hiddenValues({ ...country, options: [{ value: 'France', label: 'France' }, 'Germany'] })).toBe(false)
})

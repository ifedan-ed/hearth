// Selecting rows for bulk actions, the one way every list does it
// (AGENTS.md, "Lists"; docs/design.md, "Selecting"): the model, the hook,
// the box and the bar.
export { arraySource, rangeSource, type ListSource } from './model'
export { useSelection, touchLast, type SelectionApi, type SelectionOptions } from './useSelection'
export { NameLink, SelectBox, SelectMark, SelectionBar, useBarAtFoot, type BarAction } from './parts'

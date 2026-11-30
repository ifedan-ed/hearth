// Every Copilot tool view, one line each (the server's counterpart is
// internal/copilot/tools/all.go). A tool needs a line here only when the
// generic step line or proposal fields do not show it well; the view's
// file sits beside this one and is loaded when first drawn:
//
//   views.steps.add('draw_figure', () => import('./Picture'))
//   views.proposals.add('edit_file', () => import('./FileDiff'))
//
// docs/design.md, "How to add a Copilot tool", has the whole recipe.
import { ViewRegistry } from './registry'

export const views = new ViewRegistry()

views.proposals.add('edit_file', () => import('./FileDiff'))
views.proposals.add('edit_space_page', () => import('./FileDiff'))
views.proposals.add('write_svg', () => import('./SvgDrawing'))
views.steps.add('draw_figure', () => import('./Picture'))
views.steps.add('generate_image', () => import('./Picture'))
views.steps.add('edit_image', () => import('./Picture'))
// Presentations, reports and infographics: one chunk, one loader (Made.tsx).
const made = () => import('./Made')
for (const tool of ['make_presentation', 'revise_presentation', 'make_report', 'make_infographic']) views.steps.add(tool, made)

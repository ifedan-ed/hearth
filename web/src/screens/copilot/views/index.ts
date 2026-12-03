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
// Each loader is one chunk, shared by the tools it lists.
const picture = () => import('./Picture')
const made = () => import('./Made')
const page = () => import('./Page')
for (const [load, tools] of [
  [picture, ['draw_figure', 'generate_image', 'edit_image', 'chart_data']],
  // Presentations, reports and infographics (Made.tsx).
  [made, ['make_presentation', 'revise_presentation', 'make_report', 'make_infographic']],
  // Interactive pages (make_page, edit_page).
  [page, ['make_page', 'edit_page']],
  // Files made and saved (make_workbook).
  [() => import('./File'), ['make_workbook']],
] as const) for (const t of tools) views.steps.add(t, load)

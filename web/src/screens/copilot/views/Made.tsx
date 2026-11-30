// The cards of what the Copilot makes: a presentation (make_presentation,
// revise_presentation), a report (make_report) and an infographic
// (make_infographic), one chunk behind one loader in index.ts (each loader
// is bytes on the Copilot screen's first use, which has a ceiling:
// web/size-budget.json).
import type { ToolStep } from '../capi'
import Infographic from './Infographic'
import Presentation from './Presentation'
import type { StepViewProps } from './registry'
import Report from './Report'

/** MadeCard shows a step's presentation, report or infographic, by its view. */
export default function MadeCard(props: StepViewProps) {
  const view = (props.step as ToolStep & { view?: { report?: string; infographic?: string } }).view
  if (view?.report) return <Report {...props} />
  if (view?.infographic) return <Infographic {...props} />
  return <Presentation {...props} />
}

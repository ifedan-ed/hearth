// A tool at work in the chat: the generic step line (its label, a
// spinner while it runs, its outcome), and below it the tool's own view
// once it has finished with data to show (views/index.ts).
import { Suspense } from 'react'
import { Icon, type IconName } from '../../../ui/icons'
import type { ToolStep } from '../capi'
import { views } from './index'

/** Step draws one tool step, through its view when it has one. */
export function Step({ step }: { step: ToolStep }) {
  const View = step.state === 'done' && step.view !== undefined ? views.steps.for(step.tool) : null
  if (!View) return <StepLine step={step} />
  // The line stays above the view: a view imports nothing of this
  // module, so its chunk never pulls the chat's own code apart.
  return (
    <div className="cp-step-view">
      <StepLine step={step} />
      <Suspense fallback={null}>
        <View step={step} />
      </Suspense>
    </div>
  )
}

/** StepLine is the generic look, drawn above a tool's own view. */
export function StepLine({ step }: { step: ToolStep }) {
  const icon: IconName = step.state === 'done' ? 'check' : step.state === 'failed' ? 'alert' : 'clock'
  return (
    <div className={`cp-step cp-step-${step.state}`} data-tool={step.tool}>
      {step.state === 'running' ? <span className="cp-spin" aria-hidden /> : <Icon name={icon} size={16} />}
      <span className="cp-step-label">{step.label}</span>
      {step.note && <span className="cp-step-note">{step.note}</span>}
    </div>
  )
}

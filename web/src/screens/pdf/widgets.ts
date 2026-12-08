// The PDF's own form fields on the page: pdf.js draws each field of the
// file as a control in its annotation layer (a section per widget, with
// the input, select or textarea inside). A press on one belongs to the
// field, in every mode that leaves the form usable: the Edit mode's text
// editor and new text read presses from the pages' scroller and used to
// take it too, so a tick box over or beside printed text (a rental
// application's "❑ Yes ❑ No") opened that text for editing, or started
// new text, instead of only ticking (decisions.md, "Form fields in the
// Edit mode").

// The sections pdf.js gives a form field's widget (buttons are tick
// boxes, choices and push buttons; links are not fields).
const fieldSections = '.annotationLayer :is(.textWidgetAnnotation, .buttonWidgetAnnotation, .choiceWidgetAnnotation)'

// onFormField says whether an event's target is one of the PDF's form
// fields, or inside one.
export function onFormField(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest(fieldSections) !== null
}

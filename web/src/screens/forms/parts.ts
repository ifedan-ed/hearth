// The parts of Forms loaded after the editor, in one chunk: the Answers
// and Settings tabs, a question open for editing and the header picture.
// One chunk, not four: each chunk's name rides in the first page's preload
// map (docs/performance.md, "Forms' extras").
import './parts.css'

export { default as Answers } from './Answers'
export { default as FormSettings } from './Settings'
export { default as OpenQuestion } from './Question'
export { default as HeaderPicture } from './HeaderPicture'
export { alike, merge } from './merge'

// One add-in's side of the bridge (../bridge.ts): op and args from the
// add-in, and io to stream pieces back (part), to hear a cancel (signal)
// and to know the file open in the editor (file: its id in Files, from
// this page, never from the add-in). The answer is the promise's value;
// a refusal is an Error whose message the add-in shows.
export type IO = { part: (p: unknown) => void; signal: AbortSignal; file: number }
export type Handler = (op: string, args: Record<string, unknown>, io: IO) => Promise<unknown>

/** str is a string argument ('' when it is anything else). */
export const str = (v: unknown) => (typeof v === 'string' ? v : '')

/** unknownOp refuses an operation the add-in has no right to ask for. */
export function unknownOp(op: string): never {
  throw new Error('Unknown request: ' + op)
}

/**
 * Mailbox colours: the names the server stores (internal/mailapp
 * colours.go, in the same order) and how the page draws them. Each name
 * is a pair of shades in mail.css (--mail-c-<name>), one for light and
 * one for dark, so a colour chosen once reads well in both themes.
 */
export const COLOURS = ['blue', 'orange', 'violet', 'green', 'pink', 'teal', 'amber', 'slate'] as const
export type Colour = typeof COLOURS[number]

/** What a person reads for each colour (the picker's names). */
export const COLOUR_NAMES: Record<Colour, string> = {
  blue: 'Blue', orange: 'Orange', violet: 'Violet', green: 'Green', pink: 'Pink', teal: 'Teal', amber: 'Amber', slate: 'Slate',
}

/** The CSS colour of a mailbox colour, for style={{ background }}. */
export const colourVar = (c: string) => `var(--mail-c-${c})`

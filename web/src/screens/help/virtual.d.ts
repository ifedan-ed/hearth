// The manual as scripts/help-docs.mjs packs it at build time.
declare module 'virtual:hearth-help' {
  // One page: its title, its Markdown, and its pictures' built addresses
  // keyed by the path the Markdown writes.
  export type HelpPage = { title: string; md: string; images: Record<string, string> }
  // One "##" or "###" section of a page, as plain text for search.
  export type HelpSection = { slug: string; page: string; heading: string; anchor: string; text: string }
  // The parts (user, admin), each with its pages in the index's order.
  export const parts: { id: string; title: string; pages: { slug: string; title: string }[] }[]
  export function loadPage(part: string, slug: string): Promise<HelpPage | null>
  export function loadSearch(part: string): Promise<HelpSection[]>
}

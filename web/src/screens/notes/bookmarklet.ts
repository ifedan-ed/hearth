// The web clipper's code, for a bookmark. It takes the selection, or the
// page's main part, and opens /notes/clip here with it in the address's
// fragment, which never reaches a server (Clip.tsx).
//
// Browsers limit an address, counted as it is written, encoded: Chromium
// opens a blank tab past 2 MB, and other engines have limits of their own.
// So what no note keeps goes first (scripts, styles, hidden data, every
// attribute but a few); a page still too long loses its end, whole
// elements at a time, and says so (x); and whatever goes wrong is said in
// the page, never nothing.
export const maxAddress = 1_000_000

// clip runs in the page being clipped, so it stands alone: nothing from
// this file or any other may be used in it but its arguments.
function clip(to: string, max: number) {
  try {
    const s = getSelection()
    let d = document.createElement('div')
    const sel = !!s && s.rangeCount > 0 && !s.isCollapsed
    if (sel) for (let i = 0; i < s.rangeCount; i++) d.appendChild(s.getRangeAt(i).cloneContents())
    else d.appendChild((document.querySelector('article,main,[role=main]') || document.body).cloneNode(true))
    d.querySelectorAll('script,style,noscript,template,iframe,object,embed,link,meta,form,nav,video,audio,canvas').forEach((e) => e.remove())
    d.querySelectorAll('*').forEach((e) => {
      // A picture the page has not loaded yet has its address here.
      const late = e.getAttribute('data-src')
      if (e.tagName === 'IMG' && late && !e.getAttribute('src')) e.setAttribute('src', late)
      if (e.closest('svg')) return
      for (const a of [...e.attributes]) if (!/^(href|src|alt|title|colspan|rowspan|start|lang|class)$/.test(a.name) || (a.name === 'class' && !/lang|highlight/.test(a.value))) e.removeAttribute(a.name)
    })
    const write = (e: Element, x: boolean) => encodeURIComponent(JSON.stringify({ u: location.href, t: document.title, h: e.innerHTML, s: sel, x }).replace(/\p{Cs}/gu, ''))
    let out = write(d, false)
    if (out.length > max) {
      // The most elements, from the start, that fit.
      const whole = d
      let low = 0, high = whole.querySelectorAll('*').length
      while (low < high) {
        const mid = Math.ceil((low + high) / 2)
        d = whole.cloneNode(true) as HTMLDivElement
        ;[...d.querySelectorAll('*')].slice(mid).forEach((e) => e.remove())
        const now = write(d, true)
        if (now.length > max) high = mid - 1
        else { low = mid; out = now }
      }
      if (out.length > max) {
        // One text longer than an address takes: as much of it as fits,
        // at nine characters a letter, the most one can be.
        d = document.createElement('div')
        d.textContent = (whole.textContent || '').slice(0, max / 10)
        out = write(d, true)
      }
    }
    if (!window.open(to + '#' + out, '_blank')) throw Error('the browser stopped the new tab. Allow pop-ups for this page')
  } catch (e) {
    alert('Hearth could not clip this page: ' + (e as Error).message)
  }
}

// bookmarklet is the code for a bookmark that clips to this Hearth.
export const bookmarklet = (origin: string) => `javascript:${encodeURIComponent(`(${clip})(${JSON.stringify(origin + '/notes/clip')},${maxAddress})`)}`

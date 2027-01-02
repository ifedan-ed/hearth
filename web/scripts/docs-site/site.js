// The documentation site's one script (scripts/docs-site.mjs copies it):
// the contents drawer on phones, the open page kept in view in the
// contents column, and the search. Plain ES5 in one closure, no library:
// the site works in any browser, and without the script everything but
// the search and the drawer still reads.
(function () {
  var q = document.getElementById('q')
  var main = document.getElementById('main')
  var nav = document.getElementById('toc')
  var btn = document.querySelector('.toc-btn')
  var root = q.dataset.root
  var page = main.innerHTML
  var idx = null
  var loading = false

  // The drawer (phones): the menu button opens and closes it; a link
  // followed or Escape closes it; the page under it does not scroll.
  function drawer(open) {
    nav.classList.toggle('open', open)
    document.documentElement.classList.toggle('toc-open', open)
    btn.setAttribute('aria-expanded', open)
    if (open) reveal()
  }
  btn.addEventListener('click', function () { drawer(!nav.classList.contains('open')) })
  nav.addEventListener('click', function (e) { if (e.target.closest('a')) drawer(false) })
  document.addEventListener('keydown', function (e) { if (e.key === 'Escape' && nav.classList.contains('open')) { drawer(false); btn.focus() } })

  // A long contents column opens scrolled to the open page, a third of
  // the way down, as a manual's does; nothing moves when it is in view.
  // On phones the drawer is not drawn until opened, so it runs then.
  function reveal() {
    var here = nav.querySelector('li.open') || nav.querySelector('[aria-current]')
    if (here && here.offsetTop + Math.min(here.offsetHeight, 120) > nav.scrollTop + nav.clientHeight) nav.scrollTop = here.offsetTop - nav.clientHeight / 3
  }
  reveal()

  // A link to a place on this very page, followed while results are
  // shown, brings the page back first so the browser can jump to it.
  document.addEventListener('click', function (e) {
    var a = e.target.closest('a[href]')
    if (!a || !q.value || a.pathname !== location.pathname) return
    q.value = ''
    run()
  })

  function esc(s) { return s.replace(/[&<>"]/g, function (c) { return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c] }) }

  // The index (search-index.js, every section's words) is fetched on the
  // first search only. Keystrokes share the request. When it finishes,
  // read the field again: the reader may have changed it or pressed Escape.
  function load() {
    if (loading) return
    loading = true
    main.innerHTML = '<h1>Search</h1><p role="status">Loading…</p>'
    var s = document.createElement('script')
    s.src = root + 'search-index.js'
    function failed() {
      loading = false
      s.remove()
      if (!q.value.trim()) return
      main.innerHTML = '<h1>Search</h1><p role="alert">Could not load the search index.</p><button id="search-retry">Try again</button>'
      document.getElementById('search-retry').addEventListener('click', function () { q.focus(); run() })
    }
    s.onerror = failed
    s.onload = function () {
      if (!Array.isArray(window.HEARTH_DOCS)) return failed()
      loading = false
      idx = window.HEARTH_DOCS
      if (q.value.trim()) run()
    }
    document.head.appendChild(s)
  }

  // snip is up to 200 characters of a section around the first word
  // found, the words marked. They are found in the text itself, whatever
  // its capitals, and each piece is escaped after.
  function snip(t, w) {
    var l = t.toLowerCase(), at = t.length
    w.forEach(function (x) { var i = l.indexOf(x); if (i >= 0 && i < at) at = i })
    if (at === t.length) at = 0
    var st = Math.max(0, at - 60), part = t.slice(st, st + 200), low = part.toLowerCase(), on = [], h = ''
    w.forEach(function (x) {
      for (var i = low.indexOf(x); x.length > 1 && i >= 0; i = low.indexOf(x, i + x.length)) for (var k = 0; k < x.length; k++) on[i + k] = true
    })
    for (var a = 0, b = 0; a < part.length; a = b) {
      while (b < part.length && !on[b] === !on[a]) b++
      h += on[a] ? '<mark>' + esc(part.slice(a, b)) + '</mark>' : esc(part.slice(a, b))
    }
    return (st ? '... ' : '') + h + (st + 200 < t.length ? ' ...' : '')
  }

  // run shows the results in place of the page: every word must be in a
  // section; a word in its heading or page title counts five times. An
  // empty field brings the page back.
  function run() {
    var v = q.value.trim().toLowerCase()
    if (!v) { main.innerHTML = page; return }
    drawer(false)
    if (!idx) return load()
    var w = v.split(/\s+/), hits = []
    idx.forEach(function (e) {
      var head = (e.s + ' ' + e.p).toLowerCase(), t = e.t.toLowerCase(), sc = 0
      for (var i = 0; i < w.length; i++) {
        var a = head.indexOf(w[i]) >= 0
        if (!a && t.indexOf(w[i]) < 0) return
        sc += a ? 5 : 1
      }
      hits.push([sc, e])
    })
    hits.sort(function (a, b) { return b[0] - a[0] })
    main.innerHTML = '<h1>Search</h1>' + (hits.length ? '<ul class="results">' + hits.slice(0, 50).map(function (h) {
      var e = h[1]
      return '<li><a href="' + root + esc(e.h) + '">' + esc(e.s || e.p) + '</a><small>' + esc((e.s ? e.p + ' · ' : '') + e.g) + '</small><p>' + snip(e.t, w) + '</p></li>'
    }).join('') + '</ul>' : '<p>No results</p>')
  }
  q.addEventListener('input', run)
  q.addEventListener('keydown', function (e) { if (e.key === 'Escape') { q.value = ''; run() } })
})()

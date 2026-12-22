// Appointments' public pages (public.go), inlined. Drawn first in the
// page's own zone: when the address names no zone and the browser's is
// another, the page asks again with the browser's (before anything is
// painted: this runs in the head). A form is sent once, so a double tap
// on Book does not book and then report the time as taken.
//
// The booking steps work without any of this. With it, a step's page is
// fetched and its card put in place of the one shown (no blank screen
// between), a day's times show at once from what the month carries, the
// calendar is one stop for Tab with the arrow keys inside it, and what was
// typed comes back after the browser's own Back.
(function () {
  var h = document.documentElement, z = ''
  try { z = Intl.DateTimeFormat().resolvedOptions().timeZone || '' } catch (e) { /* an old browser: the page's zone stays */ }
  if (z && h.getAttribute('data-zone') !== z && !h.hasAttribute('data-fixed')) {
    var u = new URL(location.href)
    u.searchParams.set('tz', z)
    location.replace(u.href)
    return
  }
  var main, asked, typed, ahead = {}, day = 864e5

  function $(s) { return main.querySelector(s) }
  function el(tag, cls, text) {
    var e = document.createElement(tag)
    e.className = cls || ''
    if (text) e.textContent = text
    return e
  }

  // fetchPage gets a page of ours as a document (never run, never HTML
  // from a string).
  function fetchPage(url, body, done) {
    var x = new XMLHttpRequest()
    x.open(body ? 'POST' : 'GET', url)
    x.responseType = 'document'
    if (body) x.setRequestHeader('Content-Type', 'application/x-www-form-urlencoded')
    x.onload = function () { done(x.response && x.response.querySelector('main[data-step]') ? x.response : null) }
    x.onerror = function () { done(null) }
    x.send(body ? body.toString() : null)
    return x
  }

  // go shows url's step in this page. show names the day the keyboard is
  // on, after a month was turned with it.
  function go(url, body, push, show) {
    if (asked) asked.abort()
    var held = document.activeElement && document.activeElement.id, step = main.getAttribute('data-step')
    keepTyped()
    main.setAttribute('aria-busy', 'true')
    var got = function (doc) {
      asked = null
      // Not a step (an error page, no connection): the browser goes there.
      // What was typed stays on the screen, to press again.
      if (!doc) return body ? main.removeAttribute('aria-busy') : location.assign(url)
      if (push) history.pushState(null, '', url)
      draw(doc)
      var to = show ? nearest(show) : (held === 'prev' || held === 'next') && ($('#' + held) || $('#month')) || $('[autofocus]') || $('[data-focus]') || $('.slots .next') || $('#day') || $('#month')
      // A new step starts at its top, where the chosen time stands; the
      // calendar at what was chosen on it.
      if (main.getAttribute('data-step') !== step && step === 'time') {
        scrollTo(0, 0)
        if (to) to.focus({ preventScroll: true })
      } else if (to) focus(to)
    }
    var ready = !body && ahead[url]
    if (ready && ready.doc && Date.now() - ready.at < 6e4) got(ready.doc)
    else asked = fetchPage(url, body, got)
  }

  function draw(doc) {
    var from = doc.querySelector('main')
    ahead = {}
    document.title = doc.title
    main.className = from.className
    ;['data-step', 'data-base', 'data-query', 'aria-busy'].forEach(function (a) {
      if (from.hasAttribute(a)) main.setAttribute(a, from.getAttribute(a))
      else main.removeAttribute(a)
    })
    main.replaceChildren.apply(main, [].slice.call(from.childNodes))
    dress()
  }

  function focus(e) {
    e.focus({ preventScroll: true })
    var r = e.getBoundingClientRect()
    if (r.top < 0 || r.bottom > innerHeight * 0.75) e.scrollIntoView({ block: innerWidth > 720 ? 'nearest' : 'start' })
  }

  // What was typed, kept while this page is open only.
  function keepTyped() {
    var f = $('#details') || $('#kept')
    if (f) typed = new FormData(f)
  }
  function giveBack() {
    var f = $('#details')
    if (!f || !typed) return
    ;[].forEach.call(f.elements, function (e) {
      var v = typed.get(e.name)
      if (!v || typeof v !== 'string' || e.type === 'hidden' || e.type === 'submit') return
      if (e.type === 'radio') e.checked = e.checked || e.value === v && !f.querySelector('[name=how]:checked')
      else if (!e.value || e.name === 'country') e.value = v
    })
  }

  // dress readies the card just drawn.
  function dress() {
    giveBack()
    var t = $('.days')
    if (t) {
      t.setAttribute('role', 'grid')
      ;[].forEach.call(t.querySelectorAll('span[data-day]'), function (s) {
        s.setAttribute('role', 'button')
        s.setAttribute('aria-disabled', 'true')
        s.setAttribute('aria-label', dayName(s.getAttribute('data-day')) + ', no free times')
      })
      stop($('.days [aria-current]') || $('.days .free') || $('.days .today') || $('.days [data-day]'))
    }
    askPhone()
  }
  function dayName(d) {
    return new Intl.DateTimeFormat('en-GB', { weekday: 'long', day: 'numeric', month: 'long', timeZone: 'UTC' }).format(new Date(d))
  }
  // stop makes one day the calendar's place in the Tab order.
  function stop(e) {
    ;[].forEach.call(main.querySelectorAll('.days [data-day]'), function (x) { x.tabIndex = x === e ? 0 : -1 })
  }
  function nearest(d) {
    var e = $('[data-day="' + d + '"]')
    if (!e) {
      var all = main.querySelectorAll('.days [data-day]')
      e = all[all[0] && d < all[0].getAttribute('data-day') ? 0 : all.length - 1]
    }
    if (e) stop(e)
    return e
  }

  // The number's field is required once its way to meet is the one
  // picked, and a number typed with its + picks its country.
  function askPhone() {
    var p = $('.way .phone')
    if (p) p.querySelector('input').required = p.parentNode.querySelector('[name=how]').checked
  }
  function readPhone(i) {
    var m = /^\s*\(?(?:\+|00)([\d\s().-]*)/.exec(i.value), s = $('[name=country]')
    if (!m || !s) return
    var n = m[1].replace(/\D/g, ''), best = '', now = s.selectedOptions[0]
    ;[].forEach.call(s.options, function (o) {
      var d = (/\+(\d+)\)$/.exec(o.text) || [])[1]
      if (!d || n.indexOf(d) !== 0) return
      if (!best || d.length > best.d.length || d === best.d && (o === now || o.value === 'US')) best = { d: d, o: o }
    })
    if (best) best.o.selected = true
  }

  // chooseDay shows a day's times from what the month carries.
  function chooseDay(a) {
    var old = $('.times'), was = $('.days [aria-current]')
    if (was) was.removeAttribute('aria-current')
    a.setAttribute('aria-current', 'true')
    stop(a)
    var s = el('section', 'times'), t = el('h2', '', a.getAttribute('aria-label').split(',')[0]), list = el('ol', 'slots')
    s.setAttribute('aria-labelledby', 'day')
    t.id = 'day'
    t.tabIndex = -1
    a.getAttribute('data-times').split('|').forEach(function (x) {
      var i = x.indexOf('='), li = el('li')
      li.appendChild(slot(x.slice(0, i), x.slice(i + 1), a.getAttribute('data-day')))
      list.appendChild(li)
    })
    s.appendChild(t)
    s.appendChild(list)
    if (old) old.remove()
    var m = $('.msg')
    if (m) m.remove()
    $('.pick').appendChild(s)
    main.classList.add('wide')
    history.pushState(null, '', a.href)
    focus(t)
  }
  function slot(unix, label, date) {
    var a = el('a', 'slot', label)
    a.href = main.getAttribute('data-base') + '?d=' + date + '&t=' + unix + '&' + main.getAttribute('data-query') + '#chosen'
    a.setAttribute('data-t', unix)
    return a
  }
  // chooseTime splits a time into itself and Next.
  function chooseTime(a) {
    var was = $('.slots .on'), li = a.parentNode, n = el('a', 'button primary next', 'Next')
    if (was) {
      var o = was.firstChild
      was.className = ''
      was.removeAttribute('id')
      was.replaceChildren(slot(o.getAttribute('data-t') || new URL(was.lastChild.href).pathname.split('/').pop(), o.textContent, $('.days [aria-current]').getAttribute('data-day')))
    }
    var s = el('span', 'slot', a.textContent)
    s.setAttribute('data-t', a.getAttribute('data-t'))
    n.href = main.getAttribute('data-base') + '/' + a.getAttribute('data-t') + '?' + main.getAttribute('data-query')
    n.setAttribute('data-go', '')
    n.setAttribute('aria-label', 'Next, ' + a.textContent)
    li.className = 'on'
    li.id = 'chosen'
    li.replaceChildren(s, n)
    history.pushState(null, '', a.href)
    n.focus({ preventScroll: true })
  }

  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href]')
    // A new tab or window is the browser's.
    if (!a || !main || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    var act = a.hasAttribute('data-times') ? chooseDay : a.hasAttribute('data-t') ? chooseTime : a.hasAttribute('data-go') ? function () { go(a.href, null, true) } : null
    if (!act) return
    e.preventDefault()
    // The second tap of a double tap on a time lands on Next: not meant.
    if (e.detail > 1 && a.classList.contains('next')) return
    act(a)
  })
  document.addEventListener('submit', function (e) {
    var f = e.target, b = e.submitter
    if (b && b.hasAttribute('formaction') && main) {
      e.preventDefault()
      var data = new URLSearchParams(new FormData(f))
      data.set('keep', '1')
      return go(b.formAction, data, true)
    }
    if (f.getAttribute('data-sent')) return e.preventDefault()
    f.setAttribute('data-sent', '1')
  })
  document.addEventListener('change', function (e) { if (e.target.name === 'how') askPhone() })
  document.addEventListener('input', function (e) { if (e.target.name === 'phone') readPhone(e.target) })

  // The calendar by keyboard: days and weeks with the arrows, the week's
  // ends with Home and End, months with Page Up and Page Down.
  document.addEventListener('keydown', function (e) {
    var c = e.target.closest && e.target.closest('.days [data-day]')
    if (!c || e.metaKey || e.ctrlKey || e.altKey) return
    if (e.key === ' ') {
      e.preventDefault()
      return c.click()
    }
    var d = c.getAttribute('data-day'), at = Date.parse(d), week = c.parentNode.parentNode.querySelectorAll('[data-day]'), to = new Date(at)
    var step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key]
    if (step) to = new Date(at + step * day)
    else if (e.key === 'Home' || e.key === 'End') to = new Date(week[e.key === 'Home' ? 0 : week.length - 1].getAttribute('data-day'))
    else if (e.key === 'PageUp' || e.key === 'PageDown') {
      var by = e.key === 'PageUp' ? -1 : 1
      to = new Date(Date.UTC(to.getUTCFullYear(), to.getUTCMonth() + by, 1))
      to = new Date(Math.min(to.getTime() + (new Date(at).getUTCDate() - 1) * day, Date.UTC(to.getUTCFullYear(), to.getUTCMonth() + 1, 0)))
    } else return
    e.preventDefault()
    to = to.toISOString().slice(0, 10)
    var there = $('[data-day="' + to + '"]'), turn = $(to < d ? '#prev' : '#next')
    if (there) {
      stop(there)
      there.focus()
    } else if (turn && turn.href) go(turn.href, null, true, to)
    else if (turn) turn.click()
  })

  // Someone reaching for the calendar will often turn the page: the next
  // month, and no more, is fetched then.
  function reach(e) {
    var n = main && e.target.closest && e.target.closest('.calendar') && $('a#next')
    if (!n || ahead[n.href]) return
    var a = ahead[n.href] = {}
    fetchPage(n.href, null, function (doc) { a.doc = doc; a.at = Date.now() })
  }
  document.addEventListener('pointerover', reach)
  document.addEventListener('focusin', reach)

  addEventListener('popstate', function () { if (main) go(location.href, null, false) })
  // A page the browser kept from before (Back from the confirmation): its
  // form may be sent again, its times may be gone.
  addEventListener('pageshow', function (e) {
    if (e.persisted && main) go(location.href, null, false)
  })
  setInterval(function () {
    var c = main && $('.clock')
    if (!c) return
    var twelve = c.hasAttribute('data-twelve')
    try {
      c.textContent = new Intl.DateTimeFormat(twelve ? 'en-US' : 'en-GB', { hour: twelve ? 'numeric' : '2-digit', minute: '2-digit', timeZone: new URLSearchParams(main.getAttribute('data-query')).get('tz') })
        .format(new Date()).toLowerCase().replace(/\u202f/g, ' ')
    } catch (x) { /* a zone this browser does not know: the time stays as it was sent */ }
  }, 15000)

  document.addEventListener('DOMContentLoaded', function () {
    main = document.querySelector('main[data-step]')
    if (main) dress()
  })
})()

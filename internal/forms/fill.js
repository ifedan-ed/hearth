// A form's fill page (public.go), inlined. It shows one section at a
// time with Back and Next, asks only the questions whose rules hold (the
// same rules as logic.go, held to testdata/logic.json; the server decides
// again), says what is wrong under a question before the page is sent
// (the server's own words), and sends the form once. Without it the page
// still works: every section shows, and the server checks everything.
(function () {
  var html = document.documentElement
  html.className += ' js'
  document.addEventListener('DOMContentLoaded', function () {
    var form = document.querySelector('form.form')
    var data = document.getElementById('form-rules')
    if (!form || !data) return
    var model = JSON.parse(data.textContent)
    var qs = {}, order = []
    model.sections.forEach(function (s) { s.questions.forEach(function (q) { qs[q.id] = q; order.push(q.id) }) })
    var sections = Array.prototype.slice.call(form.querySelectorAll('.section'))
    var at = 0

    function el(id) { return document.getElementById('q-' + id) }
    function inputs(id) { var e = el(id); return e ? Array.prototype.slice.call(e.querySelectorAll('input,textarea,select')) : [] }

    // value reads one question's answer as logic.go's Value.
    function value(id) {
      var q = qs[id], v = {}, list = inputs(id)
      if (q.kind === 'grid') {
        v.rows = {}
        q.rows.forEach(function (r, i) {
          v.rows[r] = list.filter(function (x) { return x.name === 'q.' + id + '.' + i && x.checked }).map(function (x) { return x.value })
        })
      } else if (q.kind === 'multiple') {
        v.list = list.filter(function (x) { return x.checked }).map(function (x) { return x.value })
      } else if (q.kind === 'single' || q.kind === 'scale' || q.kind === 'rating') {
        var c = list.filter(function (x) { return x.checked })[0]
        if (c) v.text = c.value
      } else if (q.kind === 'file') {
        var f = list[0]
        if (f && f.files && f.files.length) v.text = f.files[0].name
        else if (el(id).hasAttribute('data-kept')) v.text = 'kept'
      } else if (list[0]) {
        v.text = list[0].value
      }
      if ((q.kind === 'number' || q.kind === 'scale' || q.kind === 'rating') && v.text !== undefined && v.text.trim() !== '') {
        var n = Number(v.text.trim())
        if (isFinite(n)) v.num = n
      }
      return v
    }

    function empty(v) {
      if (v.text && v.text.trim() !== '') return false
      if (v.list && v.list.length) return false
      if (v.num !== undefined) return false
      for (var r in v.rows || {}) if (v.rows[r].length) return false
      return true
    }

    function numeric(kind) { return kind === 'number' || kind === 'scale' || kind === 'rating' }

    // is and holds are logic.go's Condition.is and holds.
    function is(q, v, want) {
      if (numeric(q.kind)) { var w = Number(want); return want !== '' && isFinite(w) && v.num !== undefined && v.num === w }
      if (q.kind === 'single' || q.kind === 'dropdown' || q.kind === 'date' || q.kind === 'time') return !!v.text && v.text === want
      return !!v.text && v.text.trim().toLowerCase() === (want || '').trim().toLowerCase()
    }
    function holds(c, q, v) {
      var want = c.value || ''
      switch (c.op) {
        case 'answered': return !empty(v)
        case 'empty': return empty(v)
        case 'is': return is(q, v, want)
        case 'not': return q.kind === 'multiple' ? (v.list || []).indexOf(want) < 0 : !is(q, v, want)
        case 'contains':
          if (q.kind === 'multiple') return (v.list || []).indexOf(want) >= 0
          return want !== '' && (v.text || '').toLowerCase().indexOf(want.toLowerCase()) >= 0
        case 'gt': case 'lt':
          if (numeric(q.kind)) {
            var w = Number(want)
            if (want === '' || !isFinite(w) || v.num === undefined) return false
            return c.op === 'gt' ? v.num > w : v.num < w
          }
          if (!v.text) return false
          return c.op === 'gt' ? v.text > want : v.text < want
      }
      return false
    }
    function ruleHolds(rule, shown) {
      if (!rule) return true
      var any = rule.match === 'any'
      for (var i = 0; i < rule.conditions.length; i++) {
        var c = rule.conditions[i], q = qs[c.question]
        var ok = !!q && holds(c, q, shown[c.question] ? value(c.question) : {})
        if (any && ok) return true
        if (!any && !ok) return false
      }
      return !any
    }

    // shown is logic.go's Body.Shown, over the page's answers now.
    function shownNow() {
      var shown = {}
      model.sections.forEach(function (s) {
        if (!ruleHolds(s.showIf, shown)) return
        shown[s.id] = true
        s.questions.forEach(function (q) { if (ruleHolds(q.showIf, shown)) shown[q.id] = true })
      })
      return shown
    }

    // apply takes the questions and sections not asked off the page (and
    // their fields out of what is sent), and shows the current section.
    function apply() {
      var shown = shownNow()
      sections.forEach(function (s) { toggle(s, shown[s.getAttribute('data-section')]) })
      order.forEach(function (id) { var e = el(id); if (e) toggle(e, shown[id]) })
      var live = sections.filter(function (s) { return shown[s.getAttribute('data-section')] })
      if (at >= live.length) at = live.length - 1
      sections.forEach(function (s) { s.hidden = live[at] !== s })
      var cur = live[at]
      if (cur) {
        cur.querySelector('.back').hidden = at === 0
        cur.querySelector('.next').hidden = at === live.length - 1
        var send = cur.querySelector('.send')
        if (send) send.hidden = at !== live.length - 1
      }
      return live
    }
    function toggle(node, on) {
      if (on) node.removeAttribute('data-off'); else node.setAttribute('data-off', '')
      if (node.classList.contains('q')) inputs(node.getAttribute('data-q')).forEach(function (x) { x.disabled = !on })
    }

    var msgs = {
      required: 'This question needs an answer.', everyRow: 'Answer every row.', number: 'Enter a number.',
      whole: 'Choose a whole number from the scale.', email: 'Enter an email address, such as name@example.com.',
      phone: 'Enter a phone number.', date: 'Enter a date.', time: 'Enter a time.', choice: 'Choose one of the choices.',
      shape: 'Enter an answer in the form this question asks for.', fileType: 'This kind of file is not taken here.',
      fileSize: 'The file is too large.'
    }
    function num(e, name) { var s = e.getAttribute(name); return s === null ? null : Number(s) }

    // problem is what is wrong with one question's answer ('' for
    // nothing): answer.go's checkValue and checkFile.
    function problem(id) {
      var q = qs[id], e = el(id), v = value(id)
      var min = num(e, 'data-min'), max = num(e, 'data-max')
      if (q.kind === 'grid') {
        if (!e.hasAttribute('data-required')) return ''
        for (var r in v.rows) if (!v.rows[r].length) return msgs.everyRow
        return ''
      }
      if (empty(v)) return e.hasAttribute('data-required') ? msgs.required : ''
      var text = (v.text || '').trim(), len = Array.from(text).length
      switch (q.kind) {
        case 'short': case 'long':
          var most = q.kind === 'long' ? 10000 : 1000
          if (max !== null && max < most) most = max
          if (len > most) return 'Use at most ' + most + ' characters.'
          if (min !== null && len < min) return 'Use at least ' + min + ' characters.'
          var p = e.getAttribute('data-pattern')
          // The pattern reads characters as Go does (the u flag: an emoji
          // is one), and is left to the server for a text past a short
          // answer's length, so an author's pattern never stalls the page.
          if (p && len <= 1000) {
            try { if (!new RegExp('^(?:' + p + ')$', 'u').test(text)) return e.getAttribute('data-message') || msgs.shape } catch (x) { /* the server checks */ }
          }
          return ''
        case 'number':
          if (v.num === undefined) return msgs.number
          if (min !== null && v.num < min) return 'Enter ' + min + ' or more.'
          if (max !== null && v.num > max) return 'Enter ' + max + ' or less.'
          return ''
        case 'scale': case 'rating':
          return v.num === undefined || v.num !== Math.trunc(v.num) ? msgs.whole : ''
        case 'email': return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(text) ? '' : msgs.email
        case 'phone': return /^[0-9+()./ -]{3,40}$/.test(text) ? '' : msgs.phone
        case 'date': return /^\d{4}-\d{2}-\d{2}$/.test(text) ? '' : msgs.date
        case 'time': return /^([01][0-9]|2[0-3]):[0-5][0-9]$/.test(text.slice(0, 5)) ? '' : msgs.time
        case 'multiple':
          if (min !== null && v.list.length < min) return 'Choose at least ' + min + '.'
          if (max !== null && v.list.length > max) return 'Choose at most ' + max + '.'
          return ''
        case 'file':
          var f = inputs(id)[0], file = f && f.files && f.files[0]
          if (!file) return ''
          var types = (e.getAttribute('data-types') || '').split(',').filter(Boolean)
          var ext = file.name.indexOf('.') >= 0 ? file.name.split('.').pop().toLowerCase() : ''
          if (types.length && types.indexOf(ext) < 0) return msgs.fileType
          if (file.size > (num(e, 'data-max-mb') || 10) * 1048576) return msgs.fileSize
          return ''
      }
      return ''
    }

    // check says what is wrong under each asked question of a section,
    // and focuses the first; true when nothing is.
    function check(section) {
      var first = null
      Array.prototype.slice.call(section.querySelectorAll('.q')).forEach(function (e) {
        var id = e.getAttribute('data-q'), msg = e.hasAttribute('data-off') ? '' : problem(id)
        show(e, id, msg)
        if (msg && !first) first = e
      })
      if (first) {
        var f = first.querySelector('input:not([type=hidden]),textarea,select')
        if (f) f.focus()
        first.scrollIntoView({ block: 'center' })
      }
      return !first
    }
    function show(e, id, msg) {
      var p = document.getElementById(id + '-e')
      if (p) { p.textContent = msg; p.hidden = !msg }
      e.classList.toggle('bad', !!msg)
      inputs(id).forEach(function (x) { if (x.type !== 'radio' && x.type !== 'checkbox') { if (msg) x.setAttribute('aria-invalid', 'true'); else x.removeAttribute('aria-invalid') } })
    }

    function go(step) {
      var live = apply()
      if (step > 0 && !check(live[at])) return
      at = Math.max(0, Math.min(live.length - 1, at + step))
      live = apply()
      var h = live[at].querySelector('h2')
      if (h) { h.setAttribute('tabindex', '-1'); h.focus() }
      window.scrollTo(0, 0)
    }

    form.addEventListener('click', function (ev) {
      var b = ev.target.closest && ev.target.closest('button')
      if (!b) return
      if (b.classList.contains('next')) go(1)
      if (b.classList.contains('back')) go(-1)
    })
    form.addEventListener('input', function (ev) {
      apply()
      var q = ev.target.closest && ev.target.closest('.q')
      // A message goes away as soon as the answer is right.
      if (q && q.classList.contains('bad')) show(q, q.getAttribute('data-q'), problem(q.getAttribute('data-q')))
    })
    form.addEventListener('change', apply)
    form.addEventListener('submit', function (ev) {
      if (form.getAttribute('data-preview')) { ev.preventDefault(); return }
      var live = apply()
      for (var i = 0; i < live.length; i++) {
        if (!check(live[i])) {
          ev.preventDefault()
          at = i
          apply()
          check(live[i])
          return
        }
      }
      if (form.getAttribute('data-sent')) { ev.preventDefault(); return }
      form.setAttribute('data-sent', '1')
    })
    // A page drawn again by the server with problems opens at the first.
    var bad = form.querySelector('.q.bad')
    var live = apply()
    if (bad) {
      for (var i = 0; i < live.length; i++) if (live[i].contains(bad)) at = i
      apply()
    }
  })
})()

// Appointments' public pages (public.go), inlined. Drawn first in the
// page's own zone: when the address names no zone and the browser's is
// another, the page asks again with the browser's (before anything is
// painted: this runs in the head). A form is sent once, so a double tap
// on Book does not book and then report the time as taken.
(function () {
  var h = document.documentElement, z = ''
  try { z = Intl.DateTimeFormat().resolvedOptions().timeZone || '' } catch (e) { /* an old browser: the page's zone stays */ }
  if (z && h.getAttribute('data-zone') !== z && !h.hasAttribute('data-fixed')) {
    var u = new URL(location.href)
    u.searchParams.set('tz', z)
    location.replace(u.href)
    return
  }
  document.addEventListener('submit', function (e) {
    var f = e.target
    if (f.getAttribute('data-sent')) {
      e.preventDefault()
      return
    }
    f.setAttribute('data-sent', '1')
  })
})()

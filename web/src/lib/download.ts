// download starts a download of href without leaving the page (a link
// clicked with the download attribute: the server's Content-Disposition
// names the file). Shared by every screen that downloads (Files' fapi
// re-exports it; Tables' export uses it).
export function download(href: string) {
  const a = document.createElement('a')
  a.href = href
  a.download = ''
  document.body.appendChild(a)
  a.click()
  a.remove()
}

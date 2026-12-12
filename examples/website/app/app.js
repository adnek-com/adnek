// Tiny history-routed SPA. adnek patches pushState/replaceState and listens to popstate, so every
// route change below is a pageview without any tracking code here.
const views = {
  '/app/': ['Dashboard', 'Numbers at a glance.'],
  '/app/reports': ['Reports', 'Monthly reports.'],
  '/app/settings': ['Settings', 'Preferences.'],
}
const render = () => {
  const [title, text] = views[location.pathname] || ['Not found', 'No such route.']
  document.title = `${title} · adnek demo shop` // set before pushState returns: the pageview carries it
  document.getElementById('view').innerHTML = `<h2>${title}</h2><p>${text}</p>`
}
document.addEventListener('click', (e) => {
  const a = e.target.closest('a[data-spa]')
  if (!a || e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
  e.preventDefault()
  if (a.pathname === location.pathname) return
  const [title] = views[a.pathname] || ['Not found']
  document.title = `${title} · adnek demo shop`
  history.pushState(null, '', a.pathname)
  render()
})
addEventListener('popstate', render)
render()

// Demo page logic. No inline scripts, so the pages also work under a strict Content-Security-Policy.
// The stub queues calls until adnek.js has loaded, and keeps buttons working if it is blocked.
window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) }

const $ = (id) => document.getElementById(id)
const stored = (k) => { try { return localStorage.getItem(k) } catch { return null } }
const store = (k, v) => { try { v == null ? localStorage.removeItem(k) : localStorage.setItem(k, v) } catch {} }

// Custom event with a numeric value and a property.
$('signup')?.addEventListener('click', (e) => {
  const b = e.currentTarget
  window.adnek('event', 'signup_click', { value: Number(b.dataset.value), props: { plan: b.dataset.plan } })
  $('signup-done').hidden = false
})

// An uncaught error in a click handler: with data-errors="true" adnek reports it as an unhandled exception.
$('break')?.addEventListener('click', () => {
  const coupon = undefined
  coupon.apply()
})

// Consent banner. adnek counts without consent (cookieless daily hash) and then reads nothing from the device.
// Consent adds a random id in localStorage, so returning visitors are recognised across days:
// adnek('consent', true | false). A stored choice is reported on every page load (the tracker reads its id only
// after this call), queued before adnek.js runs so the first pageview carries the id.
if (stored('demo_consent') === 'granted') window.adnek('consent', true)
const banner = $('consent')
const decide = (granted) => {
  window.adnek('consent', granted)
  store('demo_consent', granted ? 'granted' : 'denied')
  banner.hidden = true
}
if (banner && !stored('demo_consent')) banner.hidden = false
$('consent-accept')?.addEventListener('click', () => decide(true))
$('consent-decline')?.addEventListener('click', () => decide(false))
$('consent-reset')?.addEventListener('click', () => { store('demo_consent', null); banner.hidden = false })

// Opt-out widget (same as Settings › Privacy in adnek): adnek('optout') / adnek('optin'). The opt-out is a cookie of
// the tracking host; its state comes from GET /api/optout there, never from this page's storage.
const box = $('adnek-optout-box')
if (box) {
  const show = () => {
    $('adnek-optout-status').textContent = box.checked
      ? 'Your visits are counted anonymously, without cookies.'
      : 'You are opted out. Your visits in this browser are not counted.'
  }
  const s = document.querySelector('script[data-site]')
  if (s)
    fetch(new URL('optout', new URL(s.dataset.api || 'api/event', s.src)), { credentials: 'include' })
      .then((r) => r.json())
      .then((j) => { box.checked = !j.opted_out; show() })
      .catch(() => {})
  box.addEventListener('change', () => { window.adnek(box.checked ? 'optin' : 'optout'); show() })
  show()
}

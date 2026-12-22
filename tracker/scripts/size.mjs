// adnek.js loads on every tracked page: its budget is 3744 B (2.5 KB until the heartbeat and client hints, on for
// every site, were added: tracking.md §8; 2.75 KB until the device-access rules, the tracking-host opt-out, the cookie
// domain and the URL controls data-domains, data-spa-query, data-exclude and virtual pageviews; 3.125 KB until SPA
// navigations kept their own URL, so back right after a click loses no pageview, scroll depth and init(cfg) for
// the npm package; 3.25 KB until heatmaps (overlay check, heatmap command, sampled loading of adnek-hm.js), the
// form and media switches and the session recorder loader; 3520 B until error tracking: the early error buffer and its
// listeners, adnek('exception'), the exception-after-the-first-pageview queue and the adnek-errors.js loader, about
// 110 B that cannot move out, since errors before the capture script loads must not be lost; 3600 B until the sdk field,
// web/<version> on every request, 10-30 B by the length of VERSION, for verify_install; 3632 B until one current page:
// the title of the last pageview kept for every later request and adnek('getPage') for the extensions, I-21; 3648 B
// until sticky props, adnek('set', props, {scope}), about 75 B that cannot move out: they must reach the requests
// adnek.js sends itself, from the first pageview on, before any extension has loaded, T-04; 3712 B until the opt-out and
// opt-in requests named their site, about 12 B, so the collector refuses an opt-in that no page of that site sent, ING-3). Web
// Vitals, content tracking, form and media analytics and link decoration live in adnek-ext.js, loaded only by sites
// that enable them (1.5 KB until forms and media); heatmap capture and the overlay in adnek-hm.js, loaded only by the
// sampled page loads of sites with heatmaps and inside the overlay; adnek-rec.js (rrweb) only for consented, sampled visitors of websites
// that record; error capture (noise filter, dedupe, cap, causes) in adnek-errors.js only for data-errors. Each has a
// budget of its own: the measured size plus a small margin, so growth is a decision (+64 B each for ext, hm and errors
// when they started finding the tracker's own tag by their src instead of the first script[data-site], I-28; +128 B
// for ext with Google Consent Mode, data-consent-mode="gcm", P-07).
import { readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const BUDGETS = {
  'adnek.js': 3744,
  'adnek-ext.js': 3840,
  'adnek-hm.js': 2240,
  'adnek-rec.js': 63488,
  'adnek-errors.js': 1088,
} // bytes gzip
let over = false
for (const [file, budget] of Object.entries(BUDGETS)) {
  const code = readFileSync(new URL(`../dist/${file}`, import.meta.url))
  const size = gzipSync(code, { level: 9 }).length
  console.log(`${file}: ${code.length} B raw, ${size} B gzip (budget ${budget} B)`)
  if (size >= budget) {
    console.error(`${file} exceeds the size budget`)
    over = true
  }
}
if (over) process.exit(1)

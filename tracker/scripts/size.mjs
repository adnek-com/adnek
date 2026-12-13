// Fails if a built script exceeds its gzip size budget. Run after the build.
// adnek.js loads on every tracked page: its budget is 3.375 KB (2.5 KB until the heartbeat and client hints, on for
// every site, were added: tracking.md §8; 2.75 KB until the device-access rules, the tracking-host opt-out, the cookie
// domain and the URL controls data-domains, data-spa-query, data-exclude and virtual pageviews; 3.125 KB until SPA
// navigations kept their own URL, so back right after a click loses no pageview, scroll depth and init(cfg) for
// the npm package; 3.25 KB until heatmaps added the overlay check, the heatmap command and the sampled loading of
// adnek-hm.js, about 90 B). Web Vitals, content tracking and link decoration live in adnek-ext.js, loaded only by sites
// that enable them, heatmap capture and the overlay in adnek-hm.js, loaded only by the sampled page loads of sites with
// heatmaps and inside the overlay; both have budgets of their own.
import { readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const BUDGETS = { 'adnek.js': 3456, 'adnek-ext.js': 1536, 'adnek-hm.js': 2304 } // bytes gzip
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

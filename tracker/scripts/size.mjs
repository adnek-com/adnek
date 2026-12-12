// Fails if a built script exceeds its gzip size budget. Run after the build.
// adnek.js loads on every tracked page: its budget is 2.75 KB (2.5 KB until the heartbeat and client hints, on for
// every site, were added: tracking.md §8). Web Vitals and content tracking live in
// adnek-ext.js, loaded only by sites that enable them, with a budget of its own.
import { readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const BUDGETS = { 'adnek.js': 2816, 'adnek-ext.js': 1536 } // bytes gzip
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

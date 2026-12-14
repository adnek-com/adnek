// Bundles src/main.ts into dist/adnek.js, src/ext-main.ts into dist/adnek-ext.js, src/hm-main.ts into dist/adnek-hm.js,
// src/rec-main.ts (rrweb) into dist/adnek-rec.js and src/errors-main.ts into dist/adnek-errors.js (minified IIFEs,
// embedded in the binary), then enforces the size budgets; src/index.ts into lib/index.js, the ES module of the npm
// package (its types: tsc -p tsconfig.lib.json).
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

// The tracker sends web/<version> as sdk (src/tracker.ts): VERSION as for the web UI (Makefile, Dockerfile), else dev.
// The collector keeps versions that start with a digit and fit 32 characters with web/, so a build name
// (develop-abc1234, dev) becomes 0.0.0-<name>, a commit id (CI image builds) its first 7 characters, and the result
// is cut to 28.
const version = (process.env.VERSION || 'dev').replace(/^([0-9a-f]{7})[0-9a-f]{33}$/, '$1')
const define = {
  __ADNEK_SDK__: JSON.stringify(
    `web/${(/^\d/.test(version) ? version : `0.0.0-${version}`).slice(0, 28)}`,
  ),
}

for (const [entry, out] of [
  ['main.ts', 'adnek.js'],
  ['ext-main.ts', 'adnek-ext.js'],
  ['hm-main.ts', 'adnek-hm.js'],
  ['rec-main.ts', 'adnek-rec.js'],
  ['errors-main.ts', 'adnek-errors.js'],
]) {
  await build({
    entryPoints: [fileURLToPath(new URL(`../src/${entry}`, import.meta.url))],
    outfile: fileURLToPath(new URL(`../dist/${out}`, import.meta.url)),
    bundle: true,
    minify: true,
    format: 'iife',
    target: 'es2020',
    legalComments: 'none',
    define,
  })
}

await build({
  entryPoints: [fileURLToPath(new URL('../src/index.ts', import.meta.url))],
  outfile: fileURLToPath(new URL('../lib/index.js', import.meta.url)),
  bundle: true,
  format: 'esm',
  target: 'es2020',
  legalComments: 'none',
  define,
})

await import('./size.mjs')

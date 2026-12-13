// Bundles src/main.ts into dist/adnek.js, src/ext-main.ts into dist/adnek-ext.js, src/hm-main.ts into dist/adnek-hm.js,
// src/rec-main.ts (rrweb) into dist/adnek-rec.js and src/errors-main.ts into dist/adnek-errors.js (minified IIFEs,
// embedded in the binary), then enforces the size budgets; src/index.ts into lib/index.js, the ES module of the npm
// package (its types: tsc -p tsconfig.lib.json).
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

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
  })
}

await build({
  entryPoints: [fileURLToPath(new URL('../src/index.ts', import.meta.url))],
  outfile: fileURLToPath(new URL('../lib/index.js', import.meta.url)),
  bundle: true,
  format: 'esm',
  target: 'es2020',
  legalComments: 'none',
})

await import('./size.mjs')

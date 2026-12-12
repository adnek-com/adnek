// Bundles src/main.ts into dist/adnek.js and src/ext-main.ts into dist/adnek-ext.js (minified IIFEs), then
// enforces the size budgets.
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

for (const [entry, out] of [
  ['main.ts', 'adnek.js'],
  ['ext-main.ts', 'adnek-ext.js'],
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

await import('./size.mjs')

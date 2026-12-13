# React example for `@adnek/tracker`

A typecheck-only example of the [npm package](../../tracker/README.md): `src/analytics.ts` starts tracking with the
snippet's options, `src/App.tsx` sends typed events, an order, consent and opt-out from components. CI runs
`pnpm -r typecheck`, which checks it against the package's generated types.

Drop the two files into a React app (Vite, Next.js client components, …) and replace the site id and endpoint with
the values from the snippet in Settings › Tracking & snippets.

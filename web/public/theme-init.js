// Before first paint (same logic as src/lib/theme.ts): no stored key = follow the OS.
// adnek_theme is only stored when the user picks Light or Dark explicitly.
// External file (not inline) so the Content-Security-Policy can stay script-src 'self'.
try {
  const d = document.documentElement
  const t = localStorage.getItem('adnek_theme')
  const dark = t === 'dark' || (t !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
  d.classList.toggle('dark', dark)
  const density = localStorage.getItem('adnek_density')
  if (density === 'compact') d.dataset.density = 'compact'
  // Same order as src/lib/locale.ts: stored choice > first browser language with a UI > en.
  const ui = ['en', 'de']
  const stored = localStorage.getItem('adnek_language')
  d.lang = ui.includes(stored)
    ? stored
    : (navigator.languages || [navigator.language])
        .map((l) => l.split('-')[0].toLowerCase())
        .find((l) => ui.includes(l)) || 'en'
} catch (_) {}

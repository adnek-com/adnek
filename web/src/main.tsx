import { initI18n, t } from '@/lib/i18n'
import { reloadForNewVersion } from '@/lib/stale-chunk'
import './styles.css'

// A chunk of the previous deploy is gone: reload once for the new build (lib/stale-chunk.ts).
window.addEventListener('vite:preloadError', (e) => {
  if (reloadForNewVersion()) e.preventDefault()
})

// UI strings first: app modules may call t() at module level (lib/i18n). Without the German strings
// the app still starts, in English; without the app chunk the page says so instead of staying blank.
void initI18n()
  .catch(() => initI18n('en'))
  .then(() => import('./app'))
  .catch((e: unknown) => {
    console.error(e)
    if (reloadForNewVersion()) return
    const root = document.getElementById('root')
    if (!root) return
    const main = document.createElement('main')
    main.className = 'px-(--gutter) pt-16 text-body'
    const title = document.createElement('h1')
    title.className = 'text-title2'
    title.textContent = t("This page couldn't load")
    const hint = document.createElement('p')
    hint.className = 'text-fg-muted'
    hint.textContent = t('Reload the page if it keeps happening.')
    main.append(title, hint)
    root.replaceChildren(main)
  })

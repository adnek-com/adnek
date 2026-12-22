import { useQueryClient } from '@tanstack/react-query'
import { Link, useRouterState } from '@tanstack/react-router'
import { EmptyState } from '@/components/ui/empty-state'
import { keys } from '@/lib/api/keys'
import { t, tr } from '@/lib/i18n'
import { usePageTitle } from '@/lib/page-title'
import { AppShell } from './app-shell'

/** Root 404. Its own chunk: the root route is never auto-split, and AppShell would pull the shell into the entry. */
const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

export function NotFound() {
  const path = useRouterState({ select: (s) => s.location.pathname })
  const signedIn = useQueryClient().getQueryData(keys.me()) !== undefined
  usePageTitle(t('Page not found'))
  const body = (
    <div className="pt-16">
      <h1 className="text-center text-title1 text-fg">{t('Page not found')}</h1>
      <EmptyState title={t('Nothing lives at {path}', { path })}>
        {tr('Go to the {link} or press {keys} to search.', {
          // UX-18: the shortcut as this platform writes it.
          keys: isMac ? '⌘K' : t('Ctrl K'),
          link: (
            <Link to="/" className="link text-fg">
              {t('Overview')}
            </Link>
          ),
        })}
      </EmptyState>
    </div>
  )
  // Inside the shell when signed in, so navigation stays available (§5.1).
  return signedIn ? <AppShell>{body}</AppShell> : <main id="main">{body}</main>
}

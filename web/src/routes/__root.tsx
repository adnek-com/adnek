import { createRootRoute, lazyRouteComponent, Outlet } from '@tanstack/react-router'
import { useEffect } from 'react'
import { EmptyState } from '@/components/ui/empty-state'
import { t } from '@/lib/i18n'

export const Route = createRootRoute({
  component: Outlet,
  // Lazy: the root route is never auto-split, and the 404 renders the whole shell.
  notFoundComponent: lazyRouteComponent(() => import('@/components/layout/not-found'), 'NotFound'),
  errorComponent: RootError,
})

/** A crash below the root: a sentence and a retry, never the exception text (design-system G7). */
export function RootError({ error, reset }: { error: unknown; reset: () => void }) {
  useEffect(() => console.error(error), [error])
  return (
    <main id="main" className="pt-16">
      <EmptyState error title={t("This page couldn't load")} onRetry={reset}>
        {t('Reload the page if it keeps happening.')}
      </EmptyState>
    </main>
  )
}

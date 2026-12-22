import type { QueryClient } from '@tanstack/react-query'
import { createRootRouteWithContext, lazyRouteComponent, Outlet } from '@tanstack/react-router'
import { PageError } from '@/components/layout/page'

/** Loaders warm the query cache through the router context (`ensureQueryData`), so intent preloading fetches data too. */
export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: Outlet,
  // Lazy: the root route is never auto-split, and the 404 renders the whole shell.
  notFoundComponent: lazyRouteComponent(() => import('@/components/layout/not-found'), 'NotFound'),
  errorComponent: RootError,
})

/** A crash of the shell itself (pages crash inside the shell: routes/_app.tsx). */
export function RootError({ error, reset }: { error: unknown; reset: () => void }) {
  return (
    <main id="main" className="px-(--gutter) pt-16">
      <PageError error={error} onRetry={reset} />
    </main>
  )
}

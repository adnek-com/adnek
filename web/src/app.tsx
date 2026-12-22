/** The app, imported by main.tsx once the UI strings are loaded (module-level t() calls see them). */
import { QueryClientProvider } from '@tanstack/react-query'
import { createRouter, RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { PageSkeleton } from '@/components/layout/page'
import { Toaster } from '@/components/ui/toast'
import { TooltipProvider } from '@/components/ui/tooltip'
import { isReauth, requestReauth } from '@/features/iam/reauth'
import { startSSO } from '@/features/iam/sso-start'
import { setApiErrorHandler } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { clearToken, isPublicPath } from '@/lib/auth'
import { queryClient } from '@/lib/query-client'
import { retryAllStreams } from '@/lib/realtime'
import { routeTree } from './routeTree.gen'

const router = createRouter({
  routeTree,
  context: { queryClient },
  defaultPreload: 'intent',
  // Loaders only warm the query cache; components read it, so the router keeps no copy of its own.
  defaultPreloadStaleTime: 0,
  scrollRestoration: true,
  // A route still loading (its code chunk, a redirect) shows the page's skeleton, not a blank column.
  defaultPendingComponent: PageSkeleton,
  defaultPendingMs: 200,
})

setApiErrorHandler((e) => {
  if (e.status !== 401) return
  // Wrong password in a sign-in or confirmation form: that form shows the message.
  if (e.type === 'invalid_credentials' || isPublicPath(router.state.location.pathname)) return
  // No session yet: the route guard (requireSession) sends to /login or /setup. Also true after the
  // first of several parallel 401s cleared the cache below, so only that one redirects.
  if (!queryClient.getQueryData(keys.me())) return
  // The org requires single sign-on: continue at its identity provider and come back here.
  if (e.type === 'sso_required') {
    startSSO({ returnTo: router.state.location.href })
    return
  }
  // An org's idle/absolute timeout (§5.5) asks to confirm identity; it is not a sign-out.
  if (isReauth(e)) {
    void requestReauth().then((ok) => {
      if (!ok) return
      void queryClient.invalidateQueries()
      retryAllStreams()
    })
    return
  }
  // Session expired or revoked.
  clearToken()
  queryClient.clear()
  router.navigate({ to: '/login', search: { redirect: router.state.location.href } })
})

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

const root = document.getElementById('root')
if (!root) throw new Error('#root missing in index.html')

createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <RouterProvider router={router} />
        <Toaster />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
)

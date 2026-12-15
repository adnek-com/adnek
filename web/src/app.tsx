/** The app, imported by main.tsx once the UI strings are loaded (module-level t() calls see them). */
import { QueryClientProvider } from '@tanstack/react-query'
import { createRouter, RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { PageSkeleton } from '@/components/layout/page'
import { Toaster } from '@/components/ui/toast'
import { TooltipProvider } from '@/components/ui/tooltip'
import { isReauth, requestReauth } from '@/features/iam/reauth'
import { startSSO } from '@/features/iam/sso'
import { ApiError } from '@/lib/api/client'
import { clearToken, isPublicPath } from '@/lib/auth'
import { queryClient, setApiErrorHandler } from '@/lib/query-client'
import { routeTree } from './routeTree.gen'

const router = createRouter({
  routeTree,
  defaultPreload: 'intent',
  scrollRestoration: true,
  // A route still loading (its code chunk, a redirect) shows the page's skeleton, not a blank column.
  defaultPendingComponent: PageSkeleton,
  defaultPendingMs: 200,
})

let reauthOpen = false
setApiErrorHandler((e) => {
  if (!(e instanceof ApiError) || e.status !== 401) return
  // Wrong password in a sign-in or confirmation form: that form shows the message.
  if (e.type === 'invalid_credentials' || isPublicPath(router.state.location.pathname)) return
  // The org requires single sign-on: continue at its identity provider and come back here.
  if (e.type === 'sso_required') {
    startSSO({ returnTo: router.state.location.href })
    return
  }
  // An org's idle/absolute timeout (§5.5) asks to confirm identity; it is not a sign-out.
  if (isReauth(e)) {
    if (reauthOpen) return
    reauthOpen = true
    void requestReauth().then((ok) => {
      reauthOpen = false
      if (ok) void queryClient.invalidateQueries()
    })
    return
  }
  // Session expired or revoked. Parallel queries may all fail with 401; only the first redirects.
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

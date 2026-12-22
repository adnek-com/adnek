import { createFileRoute, Outlet, useRouter } from '@tanstack/react-router'
import { AppShell } from '@/components/layout/app-shell'
import { PageError } from '@/components/layout/page'
import { ReauthHost } from '@/features/iam/reauth-dialog'
import { requireSession } from '@/features/iam/session'
import { SSORequiredRedirect } from '@/features/iam/sso-start'
import { sitesQuery } from '@/lib/api/client'

/** Authenticated layout: no session → /login (or /setup before the first user exists). */
export const Route = createFileRoute('/_app')({
  beforeLoad: async ({ location, context }) => {
    // The shell needs the websites too: fetch them alongside /me instead of after it.
    void context.queryClient.prefetchQuery(sitesQuery)
    await requireSession(location.href)
  },
  component: () => (
    <AppShell>
      <Outlet />
      <ReauthHost />
      <SSORequiredRedirect />
    </AppShell>
  ),
  // A page that crashes keeps the shell (ledger, bar, tabs): the error sits in the content column.
  // If the shell itself throws here too, the root's error component takes over.
  errorComponent: AppError,
})

function AppError({ error, reset }: { error: unknown; reset: () => void }) {
  const router = useRouter()
  return (
    <AppShell>
      <PageError
        error={error}
        onRetry={() => {
          reset()
          void router.invalidate()
        }}
      />
    </AppShell>
  )
}

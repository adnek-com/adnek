import { createFileRoute, Outlet } from '@tanstack/react-router'
import { AppShell } from '@/components/layout/app-shell'
import { ReauthHost } from '@/features/iam/reauth-dialog'
import { requireSession } from '@/features/iam/session'
import { SSORequiredRedirect } from '@/features/iam/sso'

/** Authenticated layout: no session → /login (or /setup before the first user exists). */
export const Route = createFileRoute('/_app')({
  beforeLoad: async ({ location }) => {
    await requireSession(location.href)
  },
  component: () => (
    <AppShell>
      <Outlet />
      <ReauthHost />
      <SSORequiredRedirect />
    </AppShell>
  ),
})

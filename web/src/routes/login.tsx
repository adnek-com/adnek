import { createFileRoute } from '@tanstack/react-router'
import { LoginPage } from '@/features/iam/login'
import { safeRedirect } from '@/lib/auth'

export const Route = createFileRoute('/login')({
  validateSearch: (s: Record<string, unknown>): { redirect?: string; sso_error?: string } => {
    const redirect = safeRedirect(s.redirect)
    // sso_error: set by the SSO callback (internal/sso) when a single sign-on fails.
    const ssoError = typeof s.sso_error === 'string' ? s.sso_error.slice(0, 40) : undefined
    return { ...(redirect ? { redirect } : {}), ...(ssoError ? { sso_error: ssoError } : {}) }
  },
  component: function LoginRoute() {
    const { redirect, sso_error } = Route.useSearch()
    return <LoginPage redirect={redirect} ssoError={sso_error} />
  },
})

import { redirect } from '@tanstack/react-router'
import { ApiError } from '@/lib/api/client'
import { clearToken } from '@/lib/auth'
import { queryClient } from '@/lib/query-client'
import { getMe, getSetupStatus, logout, type Me } from './api'

/**
 * beforeLoad guard for signed-in routes: loads /me once (cookie session or the token fallback).
 * Without a session: /setup while no user exists, else /login with the return URL. Calls the API
 * directly so the global 401 handler does not race this redirect.
 */
export async function requireSession(href: string): Promise<Me> {
  const cached = queryClient.getQueryData<Me>(['me'])
  if (cached) return cached
  try {
    const me = await getMe()
    queryClient.setQueryData(['me'], me)
    return me
  } catch (e) {
    if (!(e instanceof ApiError) || e.status !== 401) throw e
    const setup = await getSetupStatus().catch(() => undefined)
    if (setup?.setup_required) throw redirect({ to: '/setup' })
    throw redirect({ to: '/login', search: { redirect: href } })
  }
}

/** Ends the session server-side (cookie) and forgets everything cached in this tab. */
export async function signOut(): Promise<void> {
  await logout().catch(() => {})
  clearToken()
  queryClient.clear()
}

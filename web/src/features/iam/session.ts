import { redirect } from '@tanstack/react-router'
import { ApiError } from '@/lib/api/client'
import { clearToken } from '@/lib/auth'
import { queryClient } from '@/lib/query-client'
import { getSetupStatus, logout, type Me, meQuery } from './api'

/**
 * beforeLoad guard for signed-in routes: loads /me once (cookie session or the token fallback).
 * Without a session: /setup while no user exists, else /login with the return URL. The app-wide 401
 * handler (app.tsx) leaves this case alone, because no /me is cached yet.
 */
export async function requireSession(href: string): Promise<Me> {
  try {
    return await queryClient.ensureQueryData(meQuery)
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

const KEY = 'adnek_token'

// Browser sign-ins use the HttpOnly session cookie (__Host-adnek_session); nothing
// about them is stored in JS. Only the secondary "Sign in with an API token" path (dev/self-host
// fallback) keeps a bearer token, per tab in sessionStorage.
// ponytail: a token in sessionStorage is still readable by XSS; drop the path with legacy tokens (M6).
function store(): Storage | undefined {
  try {
    return sessionStorage
  } catch {
    return undefined
  }
}
export const getToken = (): string | null => store()?.getItem(KEY) ?? null
export const setToken = (token: string): void => store()?.setItem(KEY, token)
export const clearToken = (): void => {
  store()?.removeItem(KEY)
  // Older builds kept the token in localStorage; never leave it behind.
  try {
    localStorage.removeItem(KEY)
  } catch {
    // Storage blocked: nothing to remove.
  }
}

/** Only same-origin paths are allowed as post-login redirect (prevents open redirects). */
export function safeRedirect(v: unknown): string | undefined {
  return typeof v === 'string' && v.startsWith('/') && !v.startsWith('//') && !v.startsWith('/\\')
    ? v
    : undefined
}

/** Routes that work without a session; a 401 there never bounces to /login. */
export const PUBLIC_PATHS = [
  '/login',
  '/setup',
  '/invite',
  '/reset-password',
  '/verify-email',
  '/oauth/consent',
  '/share', // public dashboards
]
export const isPublicPath = (path: string) =>
  PUBLIC_PATHS.some((p) => path === p || path.startsWith(`${p}/`))

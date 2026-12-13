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

// C0 control characters, DEL and backslash (and space when asked): browsers drop tabs and line breaks from URLs and
// read "\" as "/", so "/\t/evil.example" would leave the origin.
const unsafe = (s: string, space: boolean) =>
  [...s].some((c) => c < ' ' || c === '\u007f' || c === '\\' || (space && c === ' '))

/**
 * Only same-origin paths are allowed as post-login redirect (prevents open redirects): no control character, space
 * or backslash, no "//" at the start of the value or of its decoded path ("/%2F%2Fx"), and the URL must resolve to
 * this origin. internal/sso safeReturn applies the same rules to the SSO return_to.
 */
export function safeRedirect(v: unknown): string | undefined {
  if (typeof v !== 'string' || v.length > 2048 || !v.startsWith('/') || v.startsWith('//'))
    return undefined
  if (unsafe(v, true)) return undefined
  try {
    const u = new URL(v, window.location.origin)
    const path = decodeURIComponent(u.pathname)
    if (u.origin !== window.location.origin || path.startsWith('//') || unsafe(path, false))
      return undefined
  } catch {
    return undefined
  }
  return v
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

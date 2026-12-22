import { ApiError } from '@/lib/api/client'
import { t } from '@/lib/i18n'

// Step-up ("sudo mode"): sensitive operations answer 401 reauth_required when the
// sign-in is older than 10 minutes. withReauth asks the innermost registered confirmer (a
// <ReauthGate> inside the open dialog/sheet, else the app-wide <ReauthHost>) to confirm the user's
// identity, then retries once. Without one (tests, public pages) the error passes through.

type Ask = () => Promise<boolean>
/** Registered confirmers; the last one (the innermost open dialog) answers. */
const asks: Ask[] = []
const top = (): Ask | undefined => asks[asks.length - 1]

/** Registers a confirmer; returns the unregister function. */
export function registerReauth(fn: Ask): () => void {
  asks.push(fn)
  return () => {
    const i = asks.lastIndexOf(fn)
    if (i >= 0) asks.splice(i, 1)
  }
}

export const isReauth = (e: unknown) => e instanceof ApiError && e.type === 'reauth_required'

let pending: Promise<boolean> | undefined

/**
 * Asks for confirmation; resolves true once the session was re-authenticated. Concurrent asks (the
 * app-wide error handler and withReauth see the same 401) share one prompt.
 */
export function requestReauth(): Promise<boolean> {
  const ask = top()
  if (!ask) return Promise.resolve(false)
  pending ??= ask().finally(() => {
    pending = undefined
  })
  return pending
}

export async function withReauth<T>(fn: () => Promise<T>): Promise<T> {
  try {
    return await fn()
  } catch (e) {
    if (!isReauth(e) || !top()) throw e
    if (!(await requestReauth())) {
      throw new ApiError(401, t('Confirmation cancelled.'), 'reauth_cancelled')
    }
    return fn()
  }
}

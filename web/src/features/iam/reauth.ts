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

/** Asks for confirmation; resolves true once the session was re-authenticated. */
export const requestReauth = (): Promise<boolean> => top()?.() ?? Promise.resolve(false)

export async function withReauth<T>(fn: () => Promise<T>): Promise<T> {
  try {
    return await fn()
  } catch (e) {
    const ask = top()
    if (!isReauth(e) || !ask) throw e
    if (!(await ask())) throw new ApiError(401, t('Confirmation cancelled.'), 'reauth_cancelled')
    return fn()
  }
}

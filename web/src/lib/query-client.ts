import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'
import { ApiError } from '@/lib/api/client'

let onError: (e: unknown) => void = () => {}

/** app.tsx wires 401 handling (session expired → /login with return URL) once the router exists. */
export const setApiErrorHandler = (fn: (e: unknown) => void) => {
  onError = fn
}

export const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError: (e) => onError(e) }),
  mutationCache: new MutationCache({ onError: (e) => onError(e) }),
  defaultOptions: {
    queries: {
      staleTime: 60_000,
      // Client errors (bad query, auth, not found) will not fix themselves; network ones (0) may. 429 is the
      // per-org query limit (querylimit): one page fires more queries than it admits at once, so it is retried.
      retry: (n, e) =>
        e instanceof ApiError && e.status === 429
          ? n < 4
          : !(e instanceof ApiError && e.status > 0 && e.status < 500) && n < 2,
      // Retry-After plus jitter, so the rejected queries of one page do not come back as one burst again.
      retryDelay: (n, e) =>
        e instanceof ApiError && e.retryAfter
          ? e.retryAfter * 1000 + Math.random() * 1000
          : Math.min(1000 * 2 ** n, 30_000),
    },
  },
})

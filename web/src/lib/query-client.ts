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
      // Client errors (bad query, auth, not found) will not fix themselves; network ones (0) may.
      retry: (n, e) => !(e instanceof ApiError && e.status > 0 && e.status < 500) && n < 2,
    },
  },
})

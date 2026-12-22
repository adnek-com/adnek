import { QueryClient } from '@tanstack/react-query'
import { ApiError } from '@/lib/api/client'

// API errors (401, sso_required, reauth_required) reach the app-wide handler through unwrap
// (lib/api/client.ts), so queries, mutations and imperative calls share one path.
export const queryClient = new QueryClient({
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

import { createFileRoute } from '@tanstack/react-router'
import { RecordingsPage, type RecordingsSearch } from '@/features/recordings/recordings-page'

const minimum = (v: unknown) => {
  const n = Number(v)
  return Number.isInteger(n) && n > 0 && n <= 86_400 ? n : undefined
}

/** Behavior › Recordings; `dur` (seconds) and `pages` are the list's minimums. */
export const Route = createFileRoute('/_app/sites/$siteId/recordings/')({
  validateSearch: (s: Record<string, unknown>): RecordingsSearch => ({
    ...(minimum(s.dur) ? { dur: minimum(s.dur) } : {}),
    ...(minimum(s.pages) ? { pages: minimum(s.pages) } : {}),
  }),
  component: RecordingsPage,
})

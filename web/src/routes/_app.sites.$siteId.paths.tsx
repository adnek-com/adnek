import { createFileRoute } from '@tanstack/react-router'
import { STEP_OPTIONS } from '@/features/paths/paths-model'
import { PathsPage, type PathsSearch } from '@/features/paths/paths-page'

const isPage = (v: unknown): v is string => typeof v === 'string' && v !== '' && v.length <= 1024

/** Behavior › Paths; `start` or `end` anchors the paths at a page, `steps` sets their depth. */
export const Route = createFileRoute('/_app/sites/$siteId/paths')({
  validateSearch: (s: Record<string, unknown>): PathsSearch => ({
    ...(isPage(s.start) ? { start: s.start } : isPage(s.end) ? { end: s.end } : {}),
    ...(STEP_OPTIONS.includes(Number(s.steps)) ? { steps: Number(s.steps) } : {}),
  }),
  component: PathsPage,
})

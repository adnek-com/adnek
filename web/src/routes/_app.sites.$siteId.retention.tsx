import { createFileRoute } from '@tanstack/react-router'
import { RetentionPage, type RetentionSearch } from '@/features/retention/retention-page'

const condition = /^(goal_id:\d+|event_name:.{1,512})$/

/** Behavior › Retention; `by`, `g`, `entry` and `ret` define the cohort table. */
export const Route = createFileRoute('/_app/sites/$siteId/retention')({
  validateSearch: (s: Record<string, unknown>): RetentionSearch => ({
    ...(s.by === 'user' ? { by: 'user' as const } : {}),
    ...(s.g === 'day' || s.g === 'month' ? { g: s.g } : {}),
    ...(typeof s.entry === 'string' && condition.test(s.entry) ? { entry: s.entry } : {}),
    ...(typeof s.ret === 'string' && condition.test(s.ret) ? { ret: s.ret } : {}),
  }),
  component: RetentionPage,
})

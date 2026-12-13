import { createFileRoute, notFound } from '@tanstack/react-router'
import { type AttributionModel, DEFAULT_MODEL, MODELS } from '@/features/goals/attribution'
import { GoalDetail } from '@/features/goals/goals-report'

/** The attribution model and lookback live in the URL (absent: last non-direct, 30 days). */
interface GoalSearch {
  model?: AttributionModel
  lookback?: 90
}

export const Route = createFileRoute('/_app/sites/$siteId/goals/$goalId')({
  validateSearch: (s: Record<string, unknown>): GoalSearch => ({
    ...(MODELS.some((m) => m.value === s.model && m.value !== DEFAULT_MODEL)
      ? { model: s.model as AttributionModel }
      : {}),
    ...(String(s.lookback) === '90' ? { lookback: 90 as const } : {}),
  }),
  beforeLoad: ({ params }) => {
    if (!/^\d+$/.test(params.goalId)) throw notFound()
  },
  component: function GoalRoute() {
    const { goalId } = Route.useParams()
    const { model, lookback } = Route.useSearch()
    const navigate = Route.useNavigate()
    // key: another goal starts with fresh local state.
    return (
      <GoalDetail
        key={goalId}
        goalId={Number(goalId)}
        attribution={{
          model: model ?? DEFAULT_MODEL,
          lookback: lookback ?? 30,
          onChange: (m, l) =>
            navigate({
              search: (prev) => ({
                ...prev,
                model: m === DEFAULT_MODEL ? undefined : m,
                lookback: l === 90 ? 90 : undefined,
              }),
              replace: true,
            }),
        }}
      />
    )
  },
})

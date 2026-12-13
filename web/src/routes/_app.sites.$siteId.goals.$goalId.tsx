import { createFileRoute, notFound } from '@tanstack/react-router'
import {
  type AttributionModel,
  DEFAULT_HALF_LIFE,
  DEFAULT_MODEL,
  HALF_LIVES,
  type HalfLife,
  MODELS,
} from '@/features/goals/attribution'
import { GoalDetail } from '@/features/goals/goals-report'

/** The attribution model, lookback and half-life live in the URL (absent: last non-direct, 30 days, 7 days). */
interface GoalSearch {
  model?: AttributionModel
  lookback?: 90
  half_life?: HalfLife
}

export const Route = createFileRoute('/_app/sites/$siteId/goals/$goalId')({
  validateSearch: (s: Record<string, unknown>): GoalSearch => ({
    ...(MODELS.some((m) => m.value === s.model && m.value !== DEFAULT_MODEL)
      ? { model: s.model as AttributionModel }
      : {}),
    ...(String(s.lookback) === '90' ? { lookback: 90 as const } : {}),
    ...(HALF_LIVES.some((d) => d !== DEFAULT_HALF_LIFE && String(d) === String(s.half_life))
      ? { half_life: Number(s.half_life) as HalfLife }
      : {}),
  }),
  beforeLoad: ({ params }) => {
    if (!/^\d+$/.test(params.goalId)) throw notFound()
  },
  component: function GoalRoute() {
    const { goalId } = Route.useParams()
    const { model, lookback, half_life } = Route.useSearch()
    const navigate = Route.useNavigate()
    // key: another goal starts with fresh local state.
    return (
      <GoalDetail
        key={goalId}
        goalId={Number(goalId)}
        attribution={{
          settings: {
            model: model ?? DEFAULT_MODEL,
            lookback: lookback ?? 30,
            halfLife: half_life ?? DEFAULT_HALF_LIFE,
          },
          onChange: (s) =>
            navigate({
              search: (prev) => ({
                ...prev,
                model: s.model === DEFAULT_MODEL ? undefined : s.model,
                lookback: s.lookback === 90 ? 90 : undefined,
                half_life: s.halfLife === DEFAULT_HALF_LIFE ? undefined : s.halfLife,
              }),
              replace: true,
            }),
        }}
      />
    )
  },
})

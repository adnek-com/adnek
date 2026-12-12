import { createFileRoute, notFound } from '@tanstack/react-router'
import { GoalDetail } from '@/features/goals/goals-report'

export const Route = createFileRoute('/_app/sites/$siteId/goals/$goalId')({
  beforeLoad: ({ params }) => {
    if (!/^\d+$/.test(params.goalId)) throw notFound()
  },
  component: function GoalRoute() {
    const { goalId } = Route.useParams()
    // key: another goal starts with fresh local state.
    return <GoalDetail key={goalId} goalId={Number(goalId)} />
  },
})

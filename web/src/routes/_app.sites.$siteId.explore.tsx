import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { ExplorerPage, validateExploreSearch } from '@/features/explore/explorer-page'

/** Explore › Explorer: any metrics × dimensions from the catalog. */
export const Route = createFileRoute('/_app/sites/$siteId/explore')({
  validateSearch: validateExploreSearch,
  component: function ExploreRoute() {
    const search = Route.useSearch()
    const navigate = useNavigate()
    return (
      <ExplorerPage
        search={search}
        setExplore={(patch) =>
          navigate({
            to: '.',
            search: ((prev: Record<string, unknown>) => {
              const next: Record<string, unknown> = { ...prev, ...patch }
              for (const k of Object.keys(next)) if (next[k] === undefined) delete next[k]
              return next
            }) as never,
          })
        }
      />
    )
  },
})

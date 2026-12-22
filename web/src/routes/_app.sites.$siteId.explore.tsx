import { createFileRoute } from '@tanstack/react-router'
import { ExplorerPage, validateExploreSearch } from '@/features/explore/explorer-page'

/** Explore › Explorer: any metrics × dimensions from the catalog. */
export const Route = createFileRoute('/_app/sites/$siteId/explore')({
  validateSearch: validateExploreSearch,
  component: function ExploreRoute() {
    const search = Route.useSearch()
    const navigate = Route.useNavigate()
    return (
      <ExplorerPage
        search={search}
        setExplore={(patch) =>
          navigate({
            search: (prev) => {
              const next = { ...prev, ...patch }
              for (const k of Object.keys(next) as (keyof typeof next)[]) {
                if (next[k] === undefined) delete next[k]
              }
              return next
            },
          })
        }
      />
    )
  },
})

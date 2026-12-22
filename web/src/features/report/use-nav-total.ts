import { type Query, type Site, toRecords, useStats } from '@/lib/api/client'
import type { Period } from '@/lib/dates'
import { toApiFilters } from '@/lib/filters'
import { chipsOf, type SiteSearch } from '@/lib/search-params'

/** The sidebar's figure of one metric: this period and the comparison, under the URL's filters. */
export function useNavTotal(
  site: Site,
  search: SiteSearch,
  metric: string,
  period: Period | undefined,
  comparison: Period | undefined,
) {
  let filters: Query['filters'] = []
  try {
    filters = toApiFilters(chipsOf(search).chips)
  } catch {
    // Unsupported operator: the page shows the error; the ledger uses no filters.
  }
  const body = (p: Period | undefined): Query | undefined =>
    p && {
      site_ids: [site.id],
      timezone: site.timezone || 'UTC',
      ...p,
      ...(filters?.length ? { filters } : {}),
      metrics: [metric],
    }
  const now = useStats(body(period), { keepPrevious: true })
  const before = useStats(body(comparison), { keepPrevious: true })
  const value = (q: typeof now) =>
    q.data ? Number(toRecords(q.data)[0]?.[metric] ?? 0) : undefined
  const cur = value(now)
  const prev = value(before)
  return { now, cur, prev, change: prev ? ((cur ?? 0) - prev) / prev : 0 }
}

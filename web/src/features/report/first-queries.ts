/**
 * The first queries of the main site pages, built from the site and the validated URL alone, so a route loader
 * starts them beside the shell's requests and the page's own hooks find them in the cache (same key). The
 * builders are shared by the pages; feature APIs load on demand, so the entry chunk stays small.
 */
import type { QueryClient } from '@tanstack/react-query'
import { type Query, type Site, sitesQuery, statsQuery } from '@/lib/api/client'
import { type Area, areaById, OVERVIEW_KPIS } from '@/lib/areas'
import { addDays, type Period } from '@/lib/dates'
import { featureOfPath, hasFeature, isAppSite, screenArea } from '@/lib/features'
import {
  parseSort,
  type SiteSearch,
  type SiteState,
  siteState,
  siteToday,
} from '@/lib/search-params'

type Scope = Pick<Query, 'site_ids' | 'timezone' | 'filters'>

/** The KPI strip's figures for the period (MetricsPanel's first query). */
export const kpiQuery = (scope: Scope, period: Period, metrics: string[]): Query => ({
  ...scope,
  ...period,
  metrics,
})

/** The site list knows the first event (or a group has no snippet): the Overview needs no probe. */
export const knowsData = (site: Site) => Boolean(site.first_event_at) || site.kind === 'group'

/** Overview: did the site ever receive data (365-day probe)? Undefined when the site list knows. */
export const overviewProbe = (site: Site, today: string): Query | undefined =>
  knowsData(site)
    ? undefined
    : {
        site_ids: [site.id],
        timezone: site.timezone || 'UTC',
        from: addDays(today, -365),
        to: today,
        metrics: ['pageviews'],
      }

/** The Overview's KPIs: revenue for a shop, health and growth for an app. */
export const overviewKpis = (site: Site) => [
  ...OVERVIEW_KPIS,
  ...(site.features.includes('ecommerce') ? ['revenue', 'orders'] : []),
  ...(isAppSite(site) ? ['installs', 'crash_free_visitors'] : []),
]

/** Rows per page of an area report's table. */
export const AREA_PAGE = 50

/** An area report's table: the tab, its metrics and sort from the URL, the search term as a filter. */
export function areaTable(
  def: Area,
  site: Site,
  search: SiteSearch,
  base: Scope,
  period: Period,
  term: string,
) {
  const area = screenArea(def, site)
  const tab = area.tabs.some((item) => item.id === search.tab)
    ? (search.tab as string)
    : (area.tabs[0]?.id ?? '')
  const tabDef = area.tabs.find((item) => item.id === tab)
  // Scroll depth is reported only by websites with the Behavior feature (the snippet's heartbeat).
  const metrics = (tabDef?.metrics ?? area.metrics).filter(
    (m) => m !== 'avg_scroll_depth' || (hasFeature(site, 'behavior') && !isAppSite(site)),
  )
  // The dimension the tab queries (Exit pages: page rows with exits).
  const dim = tabDef?.dimension ?? tab
  // m15: the table sorts by the pressed KPI's metric when it is a column (Pages: pageviews).
  const kpiDefault =
    area.headline.kind === 'count' && area.kpis.includes(area.headline.metric)
      ? area.headline.metric
      : area.kpis[0]
  const pressed = area.kpis.includes(search.metric ?? '') ? search.metric : kpiDefault
  const defaultSort = pressed && metrics.includes(pressed) ? pressed : (metrics[0] as string)
  const sort = parseSort(search.sort) ?? { id: defaultSort, desc: true }
  const filters = [
    ...(base.filters ?? []),
    ...(term ? [{ dimension: dim, op: 'contains' as const, values: [term] }] : []),
  ]
  const table: Query = {
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    ...(filters.length ? { filters } : {}),
    metrics,
    dimensions: [dim],
    sort: [{ field: sort.id === dim ? (metrics[0] as string) : sort.id, desc: sort.desc }],
  }
  return { area, tab, tabDef, metrics, dim, pressed, defaultSort, sort, filters, table }
}

/**
 * One page of the table plus a row that tells whether there are more. B8: the totals row and share-of-total come
 * with the rows (no second aggregate query).
 */
export const areaRows = (table: Query, limit: number): Query => ({
  ...table,
  limit: limit + 1,
  totals: true,
})

/** What a page's first queries start from: the cached site and the state SiteProvider derives. */
export interface PageScope {
  site: Site
  search: SiteSearch
  today: string
  state: SiteState
}

type First = (qc: QueryClient, p: PageScope) => Promise<unknown> | undefined

/**
 * The URL params the first queries read (period, comparison, filter, tab, sort, KPI): a route's loaderDeps, so
 * opening a profile (?visitor=, ?user=) or the builder (?action=new) does not run the loader again.
 */
export const warmDeps = ({
  range,
  from,
  to,
  compare,
  cfrom,
  cto,
  f,
  tab,
  sort,
  metric,
}: SiteSearch): SiteSearch => ({ range, from, to, compare, cfrom, cto, f, tab, sort, metric })

/**
 * Starts a site page's first queries; the route loader does not await it, so navigation never waits and a
 * failure is left to the page's own query (its retry and error state). Resolves once they are in the cache.
 * Warmers only fill an empty cache (ensure*Data): data the page already has is never fetched again here, a
 * stale entry is the page's own query's to refresh.
 */
export async function warmSitePage(
  qc: QueryClient,
  siteId: string,
  search: SiteSearch,
  pathname: string,
  first: First,
): Promise<void> {
  try {
    const site = (await qc.ensureQueryData(sitesQuery)).sites?.find((s) => s.id === Number(siteId))
    if (!site) return
    // A module that is off shows its notice, not the report.
    const module = featureOfPath(pathname)
    if (module && !hasFeature(site, module)) return
    const today = siteToday(site)
    await first(qc, { site, search, today, state: siteState(site, search, today) })
  } catch {
    // the page's own query asks again and shows the error.
  }
}

export const firstOfOverview: First = async (qc, { site, today, state }) => {
  const probe = overviewProbe(site, today)
  if (probe) return qc.ensureQueryData(statsQuery(probe))
  const [{ goalsQuery }, { hasActiveGoal, withGoalKpis }] = await Promise.all([
    import('../goals/goals-api'),
    import('../goals/goal-kpis'),
  ])
  const goals = await qc.ensureQueryData(goalsQuery(site.id))
  const metrics = withGoalKpis(overviewKpis(site), hasActiveGoal(goals.goals))
  return qc.ensureQueryData(statsQuery(kpiQuery(state.base, state.period, metrics)))
}

/** Custom dimensions have a report of their own; it is not warmed. */
export const firstOfArea =
  (areaId: string): First =>
  (qc, { site, search, state }) => {
    const def = areaById(areaId)
    if (!def || def.id === 'dimensions') return undefined
    const { table } = areaTable(def, site, search, state.base, state.period, '')
    return qc.ensureQueryData(statsQuery(areaRows(table, AREA_PAGE)))
  }

export const firstOfVisits: First = async (qc, { site, state }) => {
  if (!site.visitor_log_enabled || state.filterError) return
  const { visitPagesQuery, visitsScope } = await import('../visits/visits-api')
  return qc.ensureInfiniteQueryData(
    visitPagesQuery(visitsScope(site.id, state.period, state.chips)),
  )
}

export const firstOfFunnels: First = async (qc, { site, state }) => {
  const { funnelHeadlineQueries, funnelsQuery, runBody } = await import('../funnels/funnels-api')
  const list = await qc.ensureQueryData(funnelsQuery(site.id))
  const body = runBody(state)
  if (!body) return
  const active = (list.funnels ?? []).filter((f) => !f.archived).map((f) => f.id)
  return Promise.all(funnelHeadlineQueries(site.id, active, body).map((q) => qc.ensureQueryData(q)))
}

export const firstOfGoals: First = async (qc, { site, state }) => {
  const [{ GOAL_KPIS, goalsQuery }, { hasActiveGoal, withGoalKpis }] = await Promise.all([
    import('../goals/goals-api'),
    import('../goals/goal-kpis'),
  ])
  const goals = await qc.ensureQueryData(goalsQuery(site.id))
  // Without an active goal the page shows its empty state, no figures.
  if (!hasActiveGoal(goals.goals)) return
  const metrics = withGoalKpis(GOAL_KPIS, true)
  return qc.ensureQueryData(statsQuery(kpiQuery(state.base, state.period, metrics)))
}

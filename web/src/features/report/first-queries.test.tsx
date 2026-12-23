import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api, type Site } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { areaById } from '@/lib/areas'
import type { SiteSearch } from '@/lib/search-params'
import { FunnelsPage } from '../funnels/funnels-page'
import { GoalsReport } from '../goals/goals-report'
import { Overview } from '../overview/overview'
import { VisitsPage } from '../visits/visits-page'
import { AreaReport } from './area-report'
import {
  firstOfArea,
  firstOfFunnels,
  firstOfGoals,
  firstOfOverview,
  firstOfVisits,
  warmDeps,
  warmSitePage,
} from './first-queries'
import { SiteProvider } from './site-context'

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
  useSearch: () => ({}),
  useRouterState: () => '',
  Link: () => null,
}))
vi.mock('./site-toolbar', () => ({ SiteToolbar: () => null }))
vi.mock('./trend-chart', () => ({ TrendChart: () => null }))
vi.mock('./breakdown', async (orig) => ({
  ...(await orig<typeof import('./breakdown')>()),
  BreakdownCard: () => null,
}))

const site = {
  id: 1,
  name: 'Shop',
  kind: 'website',
  domain: 'shop.test',
  timezone: 'Pacific/Auckland',
  currency: 'EUR',
  features: ['ecommerce', 'behavior', 'visits', 'goals', 'funnels'],
  first_event_at: '2026-01-02T03:04:05Z',
  visitor_log_enabled: true,
} as unknown as Site
// Range, comparison, filter, tab and sort from the URL: everything SiteProvider derives.
const search: SiteSearch = {
  range: '7d',
  compare: 'year',
  f: 'country==DE',
  tab: 'exit_page',
  sort: 'visits.asc',
}

let qc: QueryClient
beforeEach(() => {
  // Requests never answer: the test compares keys, not results.
  vi.spyOn(api, 'GET').mockReturnValue(new Promise(() => {}) as never)
  vi.spyOn(api, 'POST').mockReturnValue(new Promise(() => {}) as never)
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  qc.setQueryData(keys.sites(), { sites: [site] })
  qc.setQueryData(keys.goals(1), { goals: [{ id: 7, name: 'Signup', archived: false }] })
  qc.setQueryData(keys.funnels(1), {
    funnels: [
      { id: 3, name: 'Checkout', archived: false, steps: [] },
      { id: 4, name: 'Old', archived: true, steps: [] },
    ],
  })
})

type First = Parameters<typeof warmSitePage>[4]
const cached = () =>
  new Set(
    qc
      .getQueryCache()
      .getAll()
      .map((q) => q.queryHash),
  )

/** Runs the loader's warm-up; returns the queries it added to the cache. */
async function warmed(pathname: string, first: First) {
  const seeded = cached()
  void warmSitePage(qc, '1', search, pathname, first)
  let added: string[] = []
  await waitFor(() => {
    added = [...cached()].filter((h) => !seeded.has(h))
    expect(added.length).toBeGreaterThan(0)
  })
  return added
}

/** A skipped warm-up resolves without a request: it adds nothing to the cache. */
async function expectNothingWarmed(pathname: string, first: First, s: SiteSearch = search) {
  const seeded = cached()
  await warmSitePage(qc, '1', s, pathname, first)
  expect([...cached()].filter((h) => !seeded.has(h))).toEqual([])
}

/** The site list holds this variant of the site. */
function withSite(patch: Partial<Site>) {
  const s = { ...site, ...patch } as Site
  qc.setQueryData(keys.sites(), { sites: [s] })
  return s
}

/** The page, rendered as the site layout renders it, subscribes to every query the loader started. */
async function expectPageUses(hashes: string[], page: ReactNode, s: Site = site) {
  render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <SiteProvider site={s} sites={[s]} search={search}>
          {page}
        </SiteProvider>
      </TooltipProvider>
    </QueryClientProvider>,
  )
  await waitFor(() => {
    for (const h of hashes)
      expect(qc.getQueryCache().get(h)?.getObserversCount(), h).toBeGreaterThan(0)
  })
}

describe('route loaders start the page’s first query under its key (WEBC-2)', () => {
  it('overview: the KPI strip', async () => {
    const hashes = await warmed('/sites/1/', firstOfOverview)
    expect(hashes).toHaveLength(1)
    await expectPageUses(hashes, <Overview />)
  })

  it('overview: the first-data probe while the site list does not know the first event', async () => {
    const fresh = withSite({ first_event_at: undefined })
    const hashes = await warmed('/sites/1/', firstOfOverview)
    expect(hashes).toHaveLength(1)
    await expectPageUses(hashes, <Overview />, fresh)
  })

  it('area report: the table', async () => {
    const area = areaById('pages')
    if (!area) throw new Error('no pages area')
    const hashes = await warmed('/sites/1/pages', firstOfArea('pages'))
    expect(hashes).toHaveLength(1)
    await expectPageUses(hashes, <AreaReport area={area} />)
  })

  it('visits log: the first page', async () => {
    const hashes = await warmed('/sites/1/visits', firstOfVisits)
    expect(hashes).toHaveLength(1)
    await expectPageUses(hashes, <VisitsPage />)
  })

  it('funnels: the figures of the active funnels', async () => {
    const hashes = await warmed('/sites/1/funnels', firstOfFunnels)
    expect(hashes).toHaveLength(1)
    await expectPageUses(hashes, <FunnelsPage />)
  })

  it('goals: the KPI strip', async () => {
    const hashes = await warmed('/sites/1/goals', firstOfGoals)
    expect(hashes).toHaveLength(1)
    await expectPageUses(hashes, <GoalsReport />)
  })
})

describe('route loaders skip what the page does not ask for', () => {
  it('visits: the visitor log is off', async () => {
    withSite({ visitor_log_enabled: false })
    await expectNothingWarmed('/sites/1/visits', firstOfVisits)
  })

  it('visits and funnels: the filter in the URL is invalid', async () => {
    const bad = { ...search, f: 'nonsense' }
    await expectNothingWarmed('/sites/1/visits', firstOfVisits, bad)
    await expectNothingWarmed('/sites/1/funnels', firstOfFunnels, bad)
  })

  it('goals: no active goal, only archived ones', async () => {
    qc.setQueryData(keys.goals(1), { goals: [{ id: 7, name: 'Old', archived: true }] })
    await expectNothingWarmed('/sites/1/goals', firstOfGoals)
  })

  it('funnels: the module is off', async () => {
    withSite({ features: ['ecommerce', 'behavior', 'visits', 'goals'] })
    await expectNothingWarmed('/sites/1/funnels', firstOfFunnels)
  })
})

describe('route loaders only fill an empty cache', () => {
  it('a cached first page of visits is not fetched again, even when stale', async () => {
    const [hash] = await warmed('/sites/1/visits', firstOfVisits)
    const key = qc.getQueryCache().get(hash as string)?.queryKey ?? []
    await qc.cancelQueries({ queryKey: key })
    qc.setQueryData(key, { pages: [{ visits: [] }], pageParams: [undefined] })
    await qc.invalidateQueries({ queryKey: key })
    vi.mocked(api.GET).mockClear()
    await warmSitePage(qc, '1', search, '/sites/1/visits', firstOfVisits)
    expect(api.GET).not.toHaveBeenCalled()
  })

  it('warmDeps leaves out the profile and builder params, so opening them does not run the loader', () => {
    const deps = warmDeps({ ...search, visitor: 'v1', user: 'u1', action: 'new' } as SiteSearch)
    expect(JSON.parse(JSON.stringify(deps))).toEqual(search)
  })
})

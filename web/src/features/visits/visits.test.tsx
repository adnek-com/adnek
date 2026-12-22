import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { offset, placeText, sourceText } from './visit-row'
import { mergeVisits, type Visit, type VisitDetail } from './visits-api'
import { VisitsPage } from './visits-page'

const nav = vi.hoisted(() => ({ navigate: vi.fn(), search: {} as Record<string, unknown> }))
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => nav.navigate,
  useSearch: () => nav.search,
  Link: ({ children }: { children: React.ReactNode }) => <a href="/settings/general">{children}</a>,
}))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
// Counts row renders: the live clock must re-render its status line only, not every row (WEBB-6).
const rows = vi.hoisted(() => ({ renders: 0 }))
vi.mock('./visit-row', async (load) => {
  const m = await load<typeof import('./visit-row')>()
  return {
    ...m,
    VisitRow: (p: Parameters<typeof m.VisitRow>[0]) => {
      rows.renders++
      return m.VisitRow(p)
    },
  }
})
const ctx = vi.hoisted(() => ({ logOn: true }))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Shop', timezone: 'UTC', currency: 'EUR', visitor_log_enabled: ctx.logOn },
    period: { from: '2026-12-01', to: '2026-12-10' },
    today: '2026-12-10',
    chips: [],
  }),
}))

const visit = (id: string, start: string, extra: Partial<Visit> = {}): Visit => ({
  id,
  visitor_id: `${id}visitorKey00000000`,
  persistent_visitor: false,
  start,
  end: start,
  duration: 252,
  actions: 7,
  pageviews: 5,
  events: 1,
  outlinks: 1,
  downloads: 0,
  entry_page: '/pricing',
  exit_page: '/signup',
  channel: 'search',
  referrer_host: 'google.com',
  utm_source: '',
  utm_medium: '',
  utm_campaign: '',
  country: 'DE',
  region: '',
  city: 'Berlin',
  device_type: 'desktop',
  os: 'Windows',
  browser: 'Chrome',
  goals: [{ id: 7, name: 'Signup' }],
  goal_revenue: 49,
  orders: 0,
  order_revenue: 0,
  ...extra,
})

const detail: VisitDetail = {
  ...visit('a', '2026-12-10T14:02:00Z'),
  truncated: false,
  recording_ids: [],
  action_list: [
    {
      ts: '2026-12-10T14:02:00Z',
      offset: 0,
      duration: 42,
      type: 'pageview',
      path: '/pricing',
      title: 'Pricing',
      name: '',
      value: 0,
      revenue: 0,
      goals: [],
    },
    {
      ts: '2026-12-10T14:02:42Z',
      offset: 42,
      duration: null,
      type: 'event',
      path: '/pricing',
      title: '',
      name: 'signup_click',
      value: 1,
      revenue: 0,
      goals: [{ id: 7, name: 'Signup' }],
    },
  ],
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })
const fail = (status: number, type: string) =>
  Promise.resolve({
    error: { type, detail: 'nope' },
    response: new Response(null, { status }),
  })

function renderPage(perms = ['stats:read', 'visits:read', 'sites:manage']) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1 },
    orgs: [{ id: 1, name: 'Acme', role: 'admin', permissions: perms }],
  })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <VisitsPage />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('visits log', () => {
  beforeEach(() => {
    ctx.logOn = true
    nav.navigate.mockReset()
    vi.restoreAllMocks()
  })

  it('lists visits as disclosures and expands the action timeline', async () => {
    const get = vi
      .spyOn(api, 'GET')
      .mockImplementation(((path: string) =>
        path.endsWith('{visit_id}')
          ? ok(detail)
          : ok({ visits: [visit('a', '2026-12-10T14:02:00Z')] })) as never)
    renderPage()
    const list = await screen.findByRole('list', { name: 'Visits, newest first' })
    const row = within(list).getByRole('button', { name: /^Visit at .*Show actions$/ })
    expect(row).toHaveAccessibleName(
      expect.stringContaining('from Search · google.com, Berlin, Germany'),
    )
    expect(row).toHaveAttribute('aria-expanded', 'false')
    expect(within(list).getByText('1 goal · €49.00')).toBeInTheDocument()

    row.focus()
    await userEvent.keyboard('{Enter}')
    expect(row).toHaveAttribute('aria-expanded', 'true')
    const timeline = await screen.findByRole('region', { name: /^Actions of the visit at / })
    expect(await within(timeline).findByText('signup_click')).toBeInTheDocument()
    expect(within(timeline).getByText('Goal: Signup')).toBeInTheDocument()
    expect(get).toHaveBeenCalledWith('/api/v1/sites/{id}/visits/{visit_id}', {
      params: { path: { id: 1, visit_id: 'a' } },
    })

    await userEvent.click(
      within(list).getByRole('button', { name: 'Visitor avisit, open profile' }),
    )
    expect(nav.navigate).toHaveBeenCalled()
  })

  it('explains a switched-off visitor log, with the setting for admins', () => {
    ctx.logOn = false
    const get = vi.spyOn(api, 'GET')
    renderPage()
    expect(screen.getByText('The visits log is off')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Turn on in Settings' })).toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  })

  it('explains missing visitor-level access', async () => {
    vi.spyOn(api, 'GET').mockImplementation((() => fail(403, 'visitor_data')) as never)
    renderPage(['stats:read'])
    expect(
      await screen.findByText("Visitor-level data isn't included in your access"),
    ).toBeInTheDocument()
  })

  it('opens the user profile of a user id: every visit from all devices', async () => {
    const uid = 'ab12'.repeat(16)
    nav.search = { user: uid }
    const get = vi.spyOn(api, 'GET').mockImplementation(((path: string) =>
      path.endsWith('{user_id}')
        ? ok({
            user_id: uid,
            visitors: 2,
            searched_from: '2025-12-10T00:00:00Z',
            searched_to: '2026-12-10T00:00:00Z',
            visit_count: 2,
            actions: 14,
            duration: 504,
            first_seen: '2026-12-09T10:00:00Z',
            last_seen: '2026-12-10T14:02:00Z',
            devices: [
              { device_type: 'desktop', browser: 'Chrome', os: 'Windows', visits: 1 },
              { device_type: 'mobile', browser: 'Safari', os: 'iOS', visits: 1 },
            ],
            locations: [],
            goals: [],
            goal_revenue: null,
            orders: 0,
            order_revenue: 0,
            visits: [visit('a', '2026-12-10T14:02:00Z'), visit('b', '2026-12-09T10:00:00Z')],
            truncated: false,
          })
        : ok({ visits: [] })) as never)
    renderPage()
    const panel = await screen.findByRole('dialog')
    expect(within(panel).getByText('User ab12ab12')).toBeInTheDocument()
    expect(
      await within(panel).findByText(
        '2 browsers or devices. Visits with this user ID in the last 366 days are shown.',
      ),
    ).toBeInTheDocument()
    expect(get).toHaveBeenCalledWith('/api/v1/sites/{id}/users/{user_id}', {
      params: { path: { id: 1, user_id: uid } },
    })
    nav.search = {}
  })

  it('ticks the live status without re-rendering the rows (WEBB-6)', async () => {
    vi.spyOn(api, 'GET').mockImplementation(((path: string) =>
      path.endsWith('{visit_id}')
        ? ok(detail)
        : ok({ visits: [visit('a', '2026-12-10T14:02:00Z')] })) as never)
    renderPage()
    await screen.findByRole('list', { name: 'Visits, newest first' })
    await new Promise((r) => setTimeout(r, 300))
    const before = rows.renders
    await new Promise((r) => setTimeout(r, 2100))
    expect(rows.renders).toBe(before)
  })

  it('pages with Load 25 more', async () => {
    const get = vi
      .spyOn(api, 'GET')
      .mockImplementation(((_: string, o: { params: { query: { cursor?: string } } }) =>
        o.params.query.cursor
          ? ok({ visits: [visit('b', '2026-12-09T10:00:00Z')] })
          : ok({ visits: [visit('a', '2026-12-10T14:02:00Z')], next_cursor: 'c1' })) as never)
    renderPage()
    await userEvent.click(await screen.findByRole('button', { name: 'Load 25 more' }))
    await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(2))
    expect(get.mock.calls[1]?.[1]).toMatchObject({ params: { query: { cursor: 'c1' } } })
    expect(screen.getByText('All 2 visits in this period')).toBeInTheDocument()
  })
})

describe('helpers', () => {
  it('merges polled visits over pages, newest first', () => {
    const old = visit('a', '2026-12-10T10:00:00Z', { actions: 1 })
    const got = mergeVisits(
      [visit('a', '2026-12-10T10:00:00Z', { actions: 3 }), visit('n', '2026-12-10T11:00:00Z')],
      [old, visit('o', '2026-12-09T10:00:00Z')],
    )
    expect(got.map((v) => v.id)).toEqual(['n', 'a', 'o'])
    expect(got[1]?.actions).toBe(3)
  })
  it('formats source, place and offsets', () => {
    expect(sourceText(visit('a', '', { channel: '', referrer_host: '' }))).toBe('Direct / none')
    expect(
      sourceText(
        visit('a', '', { channel: 'campaign', utm_campaign: 'spring', utm_source: 'news' }),
      ),
    ).toBe('Campaign · spring (news)')
    expect(placeText({ city: '', region: '', country: '' })).toBe('Unknown location')
    expect(offset(42)).toBe('0:42')
    expect(offset(3725)).toBe('1:02:05')
  })
})

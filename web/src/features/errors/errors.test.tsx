import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { alertErrors, kindOf, ruleText } from '@/features/notify/notify-api'
import { api } from '@/lib/api/client'
import { errorMetricLabel } from '@/lib/features'
import { initI18n, t } from '@/lib/i18n'
import { ErrorGroupPage } from './error-group-page'
import { ErrorGroupsPage } from './error-groups-page'
import {
  type ErrorGroup,
  errorMarkdown,
  isNew,
  stateLabel,
  validateErrorFilters,
} from './errors-api'

// Radix measures with ResizeObserver, which jsdom lacks.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const ctx = vi.hoisted(() => ({
  kind: 'website' as 'website' | 'app',
  search: {} as Record<string, unknown>,
  chips: [] as { dimension: string; op: 'is'; values: string[] }[],
  setSearch: vi.fn(),
  can: true,
}))
vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: React.ReactNode }) => <a href="/x">{children}</a>,
  useNavigate: () => vi.fn(),
  useSearch: () => ctx.search,
  useRouterState: () => false,
}))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title, actions }: { title: string; actions?: React.ReactNode }) => (
    <header>
      <h1>{title}</h1>
      {actions}
    </header>
  ),
}))
vi.mock('@/features/report/metrics-panel', () => ({
  MetricsPanel: ({ kpis, labels }: { kpis: string[]; labels?: Record<string, string> }) => (
    <ul aria-label="KPIs">
      {kpis.map((k) => (
        <li key={k}>{labels?.[k] ?? errorMetricLabel(k, { kind: ctx.kind }) ?? k}</li>
      ))}
    </ul>
  ),
}))
vi.mock('@/features/report/breakdown', () => ({
  TopRows: (p: {
    dimension: string
    metrics: string[]
    shareOf?: string
    labels?: Record<string, string>
  }) => (
    <p
      data-metrics={p.metrics.join(',')}
      data-share={p.shareOf}
      data-labels={JSON.stringify(p.labels ?? {})}
    >{`rows of ${p.dimension}`}</p>
  ),
}))
vi.mock('@/features/iam/api', async (orig) => ({
  ...(await orig<typeof import('@/features/iam/api')>()),
  useCan: () => ctx.can,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: {
      id: 1,
      name: 'Shop',
      kind: ctx.kind,
      timezone: 'UTC',
      first_event_at: '2026-01-01T00:00:00Z',
    },
    base: { site_ids: [1], timezone: 'UTC' },
    period: { from: '2026-12-01', to: '2026-12-13' },
    search: ctx.search,
    chips: ctx.chips,
    setSearch: ctx.setSearch,
    timezone: 'UTC',
  }),
}))

/** Viewport: wide (≥ 768 px) or a phone; jsdom has no matchMedia. */
function setWide(wide: boolean) {
  globalThis.matchMedia = ((q: string) => ({
    matches: wide && q.includes('min-width'),
    addEventListener() {},
    removeEventListener() {},
  })) as never
  // DataTable switches to list rows by its own width (container rule), not the viewport.
  HTMLElement.prototype.getBoundingClientRect = () => ({ width: wide ? 900 : 375 }) as DOMRect
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })

const group = (p: Partial<ErrorGroup>): ErrorGroup => ({
  fingerprint: '0123456789abcdef',
  type: 'TypeError',
  message: "Cannot read properties of undefined (reading 'id')",
  source: 'browser',
  events: 42,
  unhandled: 40,
  visitors: 7,
  first_seen: '2026-11-01T10:00:00Z',
  last_seen: '2026-12-12T10:00:00Z',
  first_release: '2026.11.01',
  last_release: '2026.12.12',
  state: 'open',
  resolved_in_release: '',
  ...p,
})

const detail = {
  ...group({ state: 'regressed', resolved_in_release: '2026.12.01' }),
  app_version: '',
  env: 'production',
  fatal: true,
  ignored_until: null,
  release: '2026.12.12',
  route: '',
  stack: 'TypeError: x\n    at f (https://shop.example/app.js:1:2)',
}

function mockApi(d: Partial<typeof detail> = {}) {
  vi.spyOn(api, 'GET').mockImplementation(((path: string) => {
    if (path === '/api/v1/catalog')
      return ok({
        metrics: [{ id: 'exception_visitors', name: 'Visitors with errors' }],
        dimensions: [],
      })
    if (path === '/api/v1/sites/{id}/error-groups')
      return ok([
        group({}),
        group({
          fingerprint: 'fedcba9876543210',
          type: 'ChunkLoadError',
          message: '',
          state: 'regressed',
          source: 'server',
        }),
      ])
    if (path === '/api/v1/sites/{id}/exceptions/{fingerprint}') return ok({ ...detail, ...d })
    return ok({})
  }) as never)
  vi.spyOn(api, 'POST').mockImplementation((() => ok({ columns: [], rows: [] })) as never)
  return vi
    .spyOn(api, 'PUT')
    .mockImplementation(((_: string, o: { body: object }) =>
      ok({ fingerprint: detail.fingerprint, ...o.body })) as never)
}

function renderIt(node: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>{node}</TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('error helpers', () => {
  it('keeps only known filter values from the URL', () => {
    expect(
      validateErrorFilters({ source: 'server', state: 'all', release: '1.2', env: '', x: 1 }),
    ).toEqual({ source: 'server', state: 'all', release: '1.2' })
    expect(validateErrorFilters({ source: 'app', state: 'new' })).toEqual({})
  })

  it('marks groups first seen within 7 days as new', () => {
    const now = Date.parse('2026-12-13T00:00:00Z')
    expect(isNew('2026-12-07T00:00:01Z', now)).toBe(true)
    expect(isNew('2026-12-05T00:00:00Z', now)).toBe(false)
  })

  it('writes Markdown with untrusted text in code spans and the stack in a block', () => {
    const md = errorMarkdown(
      { ...detail, message: 'a `b` c\nd', events: 1234, stack: 'x\n```\ny' },
      'https://a/x',
      'Europe/Berlin',
    )
    // The message is its own line, not in the heading's code span; line breaks become spaces.
    expect(md.startsWith("## `TypeError`\n\n`a 'b' c d`\n\n")).toBe(true)
    expect(md).toContain('- Events in 90 days: 1,234')
    // Dates in the site's time zone, formatted.
    expect(md).toMatch(/- First seen: Nov 1, 2026, 11:00\sAM GMT\+1 \(`2026\.11\.01`\)/)
    expect(md).toContain('- Environment: `production`')
    expect(md).toContain('- https://a/x')
    expect(md).toContain("```\nx\n'''\ny\n```")
    expect(md).not.toContain('Route')
    expect(md).toContain('- Error group: `0123456789abcdef`')
    expect(errorMarkdown(detail, 'https://a/x', 'UTC', true)).toContain(
      '- Crash group: `0123456789abcdef`',
    )
  })

  it('names the open state apart from the Open action (German Offen, not Öffnen)', async () => {
    await initI18n('de')
    try {
      expect(stateLabel('open')).toBe('Offen')
      expect(t('Open')).toBe('Öffnen')
    } finally {
      await initI18n('en')
    }
  })

  it('knows the new error group alert', () => {
    expect(kindOf('new_error_group')).toBe('errors')
    const f = {
      name: 'New errors',
      metric: 'exceptions',
      threshold: '',
      members: [1],
      channels: [],
    }
    expect(alertErrors({ ...f, condition: 'new_error_group' }).threshold).toBeUndefined()
    expect(alertErrors({ ...f, condition: 'above' }).threshold).toBe('Enter a number.')
    expect(
      ruleText({ condition: 'new_error_group', threshold: 0, period: 'hour' }, '', false),
    ).toBe('New or regressed error groups per hour')
  })
})

describe('Errors report', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    ctx.kind = 'website'
    ctx.search = {}
    ctx.setSearch.mockReset()
    ctx.can = true
    ctx.chips = []
    setWide(false)
  })

  it('says Errors, Unhandled and Error-free on websites and lists the groups with state', async () => {
    mockApi()
    renderIt(<ErrorGroupsPage />)
    expect(screen.getByRole('heading', { name: 'Errors' })).toBeInTheDocument()
    const kpis = screen.getByRole('list', { name: 'KPIs' })
    expect(within(kpis).getByText('Errors')).toBeInTheDocument()
    expect(within(kpis).getByText('Unhandled')).toBeInTheDocument()
    expect(within(kpis).getByText('Error-free visits')).toBeInTheDocument()
    expect(await within(kpis).findByText('exception_visitors')).toBeInTheDocument()
    expect((await screen.findAllByText('ChunkLoadError')).length).toBeGreaterThan(0)
    expect(screen.getAllByText('Regressed').length).toBeGreaterThan(0)
    expect(api.GET).toHaveBeenCalledWith('/api/v1/sites/{id}/error-groups', {
      params: { path: { id: 1 }, query: { from: '2026-12-01', to: '2026-12-13', limit: 500 } },
    })
  })

  it('phone rows: type and message once, then events, visitors and release', async () => {
    mockApi()
    renderIt(<ErrorGroupsPage />)
    await screen.findAllByText('ChunkLoadError')
    const list = screen.getByRole('list', { name: 'Error groups by events' })
    const row = within(list).getAllByRole('listitem')[0] as HTMLElement
    expect(within(row).getAllByText(/^Cannot read properties/)).toHaveLength(1)
    expect(row).toHaveTextContent('42 events · 7 visitors · 2026.12.12')
    expect(within(row).getByText('2026.12.12')).toHaveClass('font-mono')
    // The state ends the type line, so the figures and the release get the full width and wrap, never cut.
    const typeLine = within(row).getByText('TypeError').parentElement as HTMLElement
    expect(typeLine).toHaveTextContent(/^TypeError.*Open$/)
    const figures = within(row).getByText('2026.12.12').closest('.whitespace-normal') as HTMLElement
    expect(figures).toHaveTextContent('42 events · 7 visitors · 2026.12.12')
    expect(figures).not.toHaveTextContent('Open')
  })

  it('shows a message with line breaks on one line in the list, as sent in Details', async () => {
    mockApi({ message: 'first line\nsecond line' })
    vi.mocked(api.GET).mockImplementation(((path: string) =>
      path === '/api/v1/sites/{id}/error-groups'
        ? ok([group({ message: 'first line\n  second line' })])
        : ok({ metrics: [], dimensions: [] })) as never)
    renderIt(<ErrorGroupsPage />)
    expect(await screen.findByText('first line second line')).toBeInTheDocument()
  })

  it('passes the URL filters to the list and writes changes back', async () => {
    mockApi()
    ctx.search = { source: 'server', state: 'ignored' }
    setWide(true)
    renderIt(<ErrorGroupsPage />)
    await screen.findAllByText('ChunkLoadError')
    expect(api.GET).toHaveBeenCalledWith('/api/v1/sites/{id}/error-groups', {
      params: {
        path: { id: 1 },
        query: {
          from: '2026-12-01',
          to: '2026-12-13',
          source: 'server',
          state: 'ignored',
          limit: 500,
        },
      },
    })
    await userEvent.setup().click(screen.getByRole('radio', { name: 'All sources' }))
    expect(ctx.setSearch).toHaveBeenCalledWith({ source: undefined })
  })

  it('passes the toolbar filters (a segment is its filters) to the list in segment syntax', async () => {
    mockApi()
    ctx.chips = [
      { dimension: 'country', op: 'is', values: ['DE'] },
      { dimension: 'page', op: 'is', values: ['/checkout'] },
    ]
    renderIt(<ErrorGroupsPage />)
    await screen.findAllByText('ChunkLoadError')
    expect(api.GET).toHaveBeenCalledWith('/api/v1/sites/{id}/error-groups', {
      params: {
        path: { id: 1 },
        query: {
          from: '2026-12-01',
          to: '2026-12-13',
          filter: 'country==DE;page==%2Fcheckout',
          limit: 500,
        },
      },
    })
  })

  it('says why a visitor-level filter is refused (403 visitor_data)', async () => {
    mockApi()
    vi.mocked(api.GET).mockImplementation(((path: string) =>
      path === '/api/v1/sites/{id}/error-groups'
        ? Promise.resolve({
            error: {
              status: 403,
              type: 'visitor_data',
              detail: 'visitor-level data needs the visitor data add-on',
            },
            response: new Response(null, { status: 403 }),
          })
        : ok({ metrics: [], dimensions: [] })) as never)
    ctx.chips = [{ dimension: 'user_id', op: 'is', values: ['u1'] }]
    renderIt(<ErrorGroupsPage />)
    expect(
      await screen.findByText(
        /You can’t do this: visitor-level data needs the visitor data add-on/,
      ),
    ).toBeInTheDocument()
  })

  it('phones: one Group filters (n) button, apart from the toolbar Filters, opens the filters, labelled, in a sheet', async () => {
    mockApi()
    ctx.search = { source: 'server', state: 'ignored' }
    renderIt(<ErrorGroupsPage />)
    await screen.findAllByText('ChunkLoadError')
    expect(screen.queryByRole('radio', { name: 'All sources' })).toBeNull()
    await userEvent.setup().click(screen.getByRole('button', { name: 'Group filters (2)' }))
    const sheet = screen.getByRole('dialog', { name: 'Group filters' })
    expect(within(sheet).getByRole('combobox', { name: 'Source' })).toHaveTextContent('Server')
    expect(within(sheet).getByRole('combobox', { name: 'State' })).toHaveTextContent('Ignored')
  })

  it('keeps the app wording on App › Crashes', async () => {
    mockApi()
    ctx.kind = 'app'
    renderIt(<ErrorGroupsPage />)
    expect(screen.getByRole('heading', { name: 'Crashes' })).toBeInTheDocument()
    const kpis = screen.getByRole('list', { name: 'KPIs' })
    expect(within(kpis).getByText(/^Crash-free/)).toBeInTheDocument()
    expect(within(kpis).queryByText('Unhandled')).toBeNull()
    expect(screen.queryByRole('radio', { name: 'All sources' })).toBeNull()
  })

  it('group detail: affected visitors are exception_visitors, shares are of the errors', async () => {
    mockApi()
    renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    await screen.findByRole('heading', { name: 'TypeError' })
    const kpis = screen.getByRole('list', { name: 'KPIs' })
    expect(await within(kpis).findByText('Affected visitors')).toBeInTheDocument()
    for (const dim of ['exception_release', 'page', 'browser']) {
      const rows = screen.getByText(`rows of ${dim}`)
      expect(rows.dataset.metrics).toMatch(/,exception_visitors$/)
      // A visit dimension such as browser would share by visits (26 + 1 errors in two visits: 50 % each).
      expect(rows.dataset.share).toBe('exceptions')
      expect(JSON.parse(rows.dataset.labels ?? '{}')).toEqual({
        exception_visitors: 'Affected visitors',
      })
    }
  })

  it('sorts App › Crashes by crashes and keeps the old sort ids working', async () => {
    mockApi()
    ctx.kind = 'app'
    setWide(true)
    const sorted = async (search: Record<string, unknown>) => {
      ctx.search = search
      const { unmount } = renderIt(<ErrorGroupsPage />)
      await screen.findAllByText('ChunkLoadError')
      const th = screen
        .getAllByRole('columnheader')
        .find((h) => h.getAttribute('aria-sort') !== 'none' && h.hasAttribute('aria-sort'))
      const out = [th?.textContent, th?.getAttribute('aria-sort')]
      unmount()
      return out
    }
    expect(await sorted({})).toEqual(['Crashes', 'descending'])
    expect(await sorted({ sort: 'crashes.desc' })).toEqual(['Crashes', 'descending'])
    expect(await sorted({ sort: 'exceptions.asc' })).toEqual(['Exceptions', 'ascending'])
  })

  it('shows a group with its state and resolves it in a release', async () => {
    const put = mockApi()
    setWide(true)
    renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    expect(await screen.findByRole('heading', { name: 'TypeError' })).toBeInTheDocument()
    // Regressed: the release of the regressing event and the one it was resolved in, never "in <resolving>".
    const state = screen.getByText('Regressed').closest('dd') as HTMLElement
    expect(state).toHaveTextContent('Regressed· last seen in 2026.12.12· resolved in 2026.12.01')
    expect(within(state).getByText('2026.12.12')).toHaveClass('font-mono')
    // Details and Releases each span the row (no tall empty card beside Details); pages and browsers pair up.
    expect(screen.getByText('rows of exception_release').closest('[data-layout]')).toBeNull()
    expect(screen.getByText('Message').closest('[data-layout]')).toBeNull()
    expect(screen.getByText('rows of page').closest('[data-layout]')).toBe(
      screen.getByText('rows of browser').closest('[data-layout="6-6"]'),
    )
    // Release numbers in one typeface: the sample caption, first and last seen.
    const caption = screen.getByText(/^Latest sample, release/)
    expect(caption).toHaveTextContent('Latest sample, release 2026.12.12')
    expect(within(caption).getByText('2026.12.12')).toHaveClass('font-mono')
    expect(screen.getByText('2026.11.01')).toHaveClass('font-mono')
    expect(screen.getByRole('button', { name: /Copy as Markdown/ })).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Resolve…' }))
    const dialog = screen.getByRole('dialog', { name: 'Resolve “TypeError”?' })
    await user.type(within(dialog).getByRole('textbox', { name: 'In release' }), '2026.12.14')
    await user.click(within(dialog).getByRole('button', { name: 'Resolve' }))
    expect(put).toHaveBeenCalledWith('/api/v1/sites/{id}/error-groups/{fingerprint}/state', {
      params: { path: { id: 1, fingerprint: '0123456789abcdef' } },
      body: { state: 'resolved', resolved_in_release: '2026.12.14' },
    })
  })

  it('keeps stack lines unbroken in a sideways scroll and folds a long stack', async () => {
    const frames = Array.from(
      { length: 20 },
      (_, i) => `    at f${i} (https://shop.example/app.js:1:${i})`,
    )
    mockApi({ stack: ['TypeError: x', ...frames].join('\n') })
    renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    const region = await screen.findByRole('region', { name: 'Stack trace' })
    expect(region).toHaveClass('overflow-auto', 'max-h-96')
    expect(region.querySelector('pre')).toHaveClass('whitespace-pre')
    const toggle = screen.getByRole('button', { name: 'Show all frames' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveAttribute('aria-controls', region.id)
    await userEvent.setup().click(toggle)
    expect(region).not.toHaveClass('max-h-96')
    expect(screen.getByRole('button', { name: 'Show fewer frames' })).toHaveAttribute(
      'aria-expanded',
      'true',
    )
  })

  it('says in one line that no stack was sent', async () => {
    mockApi({ stack: '' })
    renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    expect(await screen.findByText(/^No stack trace sent: /)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Show all frames' })).toBeNull()
  })

  it('caps ignore_count and clears a failed attempt’s error when the dialog opens again', async () => {
    const put = mockApi()
    put.mockImplementationOnce((() =>
      Promise.resolve({
        error: { title: 'Internal Server Error', status: 500 },
        response: new Response(null, { status: 500 }),
      })) as never)
    setWide(true)
    renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Ignore…' }))
    let dialog = screen.getByRole('dialog', { name: 'Ignore “TypeError”?' })
    await user.click(within(dialog).getByRole('radio', { name: 'After more events' }))
    const input = within(dialog).getByRole('textbox', { name: 'More events' })
    await user.clear(input)
    await user.type(input, '1000001')
    await user.click(within(dialog).getByRole('button', { name: 'Ignore' }))
    expect(within(dialog).getByRole('alert')).toHaveTextContent(
      'Enter a whole number from 1 to 1,000,000.',
    )
    expect(put).not.toHaveBeenCalled()
    await user.clear(input)
    await user.type(input, '1000000')
    await user.click(within(dialog).getByRole('button', { name: 'Ignore' }))
    expect(put).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/error-groups/{fingerprint}/state',
      expect.objectContaining({ body: { state: 'ignored', ignore_count: 1_000_000 } }),
    )
    expect(await within(dialog).findByRole('alert')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await user.click(screen.getByRole('button', { name: 'Ignore…' }))
    dialog = screen.getByRole('dialog', { name: 'Ignore “TypeError”?' })
    expect(within(dialog).queryByRole('alert')).toBeNull()
  })

  it('ignores until n more events and hides state actions without the permission', async () => {
    const put = mockApi()
    const { unmount } = renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    const user = userEvent.setup()
    // Phones: one action in the head row, Share, Markdown and Ignore… in the ⋯ menu.
    expect(await screen.findByRole('button', { name: 'Resolve…' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Ignore…' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'More actions' }))
    expect(screen.getByRole('menuitem', { name: 'Copy link' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Copy as Markdown' })).toBeInTheDocument()
    await user.click(screen.getByRole('menuitem', { name: 'Ignore…' }))
    const dialog = screen.getByRole('dialog', { name: 'Ignore “TypeError”?' })
    await user.click(within(dialog).getByRole('radio', { name: 'After more events' }))
    await user.click(within(dialog).getByRole('button', { name: 'Ignore' }))
    expect(put).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/error-groups/{fingerprint}/state',
      expect.objectContaining({ body: { state: 'ignored', ignore_count: 100 } }),
    )
    unmount()
    ctx.can = false
    renderIt(<ErrorGroupPage fingerprint="0123456789abcdef" />)
    await screen.findByRole('heading', { name: 'TypeError' })
    expect(screen.queryByRole('button', { name: 'Resolve…' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'More actions' }))
    expect(screen.getByRole('menuitem', { name: 'Copy as Markdown' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Ignore…' })).toBeNull()
  })
})

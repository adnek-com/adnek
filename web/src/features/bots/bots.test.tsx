import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { AITrafficPage } from './ai-traffic-page'
import { type AITrafficReport, aiSeries, type BotsReport, trendSeries } from './bots-api'
import { BotsPage } from './bots-page'

vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: {
      id: 1,
      name: 'Shop',
      kind: 'website',
      timezone: 'UTC',
      first_event_at: '2025-01-01T00:00:00Z',
    },
    period: { from: '2026-03-01', to: '2026-03-03' },
    comparison: undefined,
    timezone: 'UTC',
    today: '2026-04-15',
    base: { site_ids: [1] },
  }),
  usePublishCompareNote: () => {},
}))
// ECharts needs a canvas: the chart card renders its title and the chart's summary only.
vi.mock('@/components/ui/chart', () => ({
  Chart: ({ label }: { label: string }) => <div role="img" aria-label={label} />,
  ChartCard: ({
    title,
    chart,
    empty,
  }: {
    title: string
    chart: React.ReactNode
    empty?: React.ReactNode
  }) => <section aria-label={title}>{empty ?? chart}</section>,
}))

const bots: BotsReport = {
  hits: 1234,
  bots: 3,
  pages: 2,
  categories: [
    { name: 'ai', hits: 1000 },
    { name: 'search', hits: 234 },
  ],
  sources: [{ name: 'tracker', hits: 1234 }],
  top_bots: [
    {
      bot: 'GPTBot',
      category: 'ai',
      hits: 1000,
      pages: 2,
      errors: 4,
      last_seen: '2026-03-03T10:00:00Z',
    },
    { bot: '', category: 'no_ua', hits: 1, pages: 1, errors: 0, last_seen: '2026-03-02T10:00:00Z' },
  ],
  top_pages: [{ path: '/docs', hits: 900, bots: 2, errors: 4 }],
  trend: [
    { day: '2026-03-01', category: 'search', hits: 234 },
    { day: '2026-03-03', category: 'ai', hits: 1000 },
  ],
}

const group = (total: number, name: string, path: string) => ({
  total,
  sources: total ? [{ name, count: total }] : [],
  pages: total ? [{ path, count: total }] : [],
})
const ai: AITrafficReport = {
  referrals: group(12, 'chatgpt.com', '/pricing'),
  agents: group(1, 'chatgpt.com', '/signup'),
  fetches: group(0, '', ''),
  crawlers: group(40, 'GPTBot', '/docs'),
  trend: [
    { day: '2026-03-02', kind: 'referrals', count: 12 },
    { day: '2026-03-02', kind: 'crawlers', count: 40 },
  ],
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })

function renderPage(page: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>{page}</TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('bots and AI traffic', () => {
  beforeEach(() => vi.restoreAllMocks())

  it('pivots the trends by day', () => {
    const days = ['2026-03-01', '2026-03-02', '2026-03-03']
    expect(trendSeries(bots.trend, days)).toEqual([
      { category: 'search', values: [234, 0, 0] },
      { category: 'ai', values: [0, 0, 1000] },
    ])
    expect(aiSeries(ai.trend, days, 'crawlers')).toEqual([0, 40, 0])
    expect(aiSeries(ai.trend, days, 'agents')).toEqual([0, 0, 0])
  })

  it('shows the bot figures, says the tracker sees few bots, lists bots and pages', async () => {
    const get = vi.spyOn(api, 'GET').mockImplementation((() => ok(bots)) as never)
    renderPage(<BotsPage />)
    const strip = await screen.findByRole('group', { name: 'Bots' })
    expect(await within(strip).findByText('1,234')).toBeInTheDocument()
    expect(get).toHaveBeenCalledWith('/api/v1/sites/{id}/bots', {
      params: { path: { id: 1 }, query: { from: '2026-03-01', to: '2026-03-03', timezone: 'UTC' } },
    })
    expect(screen.getByText(/Only bots that run JavaScript reach the tracker/)).toBeInTheDocument()
    const table = screen.getByRole('table', { name: /Bots by requests/ })
    expect(within(table).getByText('GPTBot')).toBeInTheDocument()
    expect(within(table).getByText('Unnamed bot')).toBeInTheDocument()
    expect(within(table).getAllByText('AI crawlers').length).toBe(1)
    expect(screen.getByRole('table', { name: /Pages requested by bots/ })).toHaveTextContent(
      '/docs',
    )
  })

  it('hides the coverage hint once server logs arrive', async () => {
    vi.spyOn(api, 'GET').mockImplementation((() =>
      ok({ ...bots, sources: [{ name: 'log', hits: 1234 }] })) as never)
    renderPage(<BotsPage />)
    await screen.findByRole('table', { name: /Bots by requests/ })
    expect(screen.queryByText(/Only bots that run JavaScript/)).not.toBeInTheDocument()
  })

  it('shows the four kinds of AI traffic with their sources', async () => {
    vi.spyOn(api, 'GET').mockImplementation((() => ok(ai)) as never)
    renderPage(<AITrafficPage />)
    const strip = await screen.findByRole('group', { name: 'AI traffic' })
    expect(await within(strip).findByText('12')).toBeInTheDocument()
    expect(within(strip).getByText('40')).toBeInTheDocument()
    expect(screen.getByRole('table', { name: /AI referrals by Source/ })).toHaveTextContent(
      'chatgpt.com',
    )
    expect(screen.getByRole('table', { name: /AI crawler requests by Bot/ })).toHaveTextContent(
      'GPTBot',
    )
  })
})

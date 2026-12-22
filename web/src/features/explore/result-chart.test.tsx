import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/lib/api/client'
import { ResultChart } from './explorer-page'

vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({ site: { id: 1, org_id: 1, currency: 'EUR' } }),
}))
// ECharts needs a canvas: the mock records what the chart receives.
const seen: { option: unknown; count: number; describe: (i: number) => string }[] = []
vi.mock('@/components/ui/chart', () => ({
  Chart: (p: { option: unknown; pointCount: number; describePoint: (i: number) => string }) => {
    seen.push({ option: p.option, count: p.pointCount, describe: p.describePoint })
    return <div role="img" />
  },
  ChartCard: ({ chart }: { chart: React.ReactNode }) => <section>{chart}</section>,
}))

const catalog = {
  metrics: [{ id: 'visitors', name: 'Visitors', unit: 'count', good_direction: 'up' }],
  dimensions: [{ id: 'channel', name: 'Channel' }],
}

describe('explorer result chart', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    seen.length = 0
  })

  it('keeps its option across unrelated re-renders and reads its points out (WEBB-7, WEBB-8)', async () => {
    vi.spyOn(api, 'GET').mockImplementation(((path: string) =>
      Promise.resolve({
        data: path === '/api/v1/catalog' ? catalog : { metrics: [] },
        response: new Response(null, { status: 200 }),
      })) as never)
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const rows = [
      { channel: 'search', visitors: 30 },
      { channel: 'direct', visitors: 10 },
    ]
    const props = {
      chart: 'bar',
      def: { metrics: ['visitors'], dimensions: ['channel'] },
      rows,
      prevRows: [],
      loading: false,
      siteNames: new Map<string, string>(),
    }
    const ui = (controls: string) => (
      <QueryClientProvider client={qc}>
        <ResultChart {...props} controls={controls} />
      </QueryClientProvider>
    )
    const { rerender } = render(ui('a'))
    await screen.findByRole('img')
    await vi.waitFor(() => expect(qc.isFetching()).toBe(0))
    rerender(ui('a'))
    const before = seen.at(-1)
    // A table sort re-renders the page with the same data: the chart must not redraw.
    rerender(ui('b'))
    expect(seen.at(-1)?.option).toBe(before?.option)
    expect(before?.count).toBe(2)
    expect(before?.describe(0)).toBe('Search: 30 visitors')
  })
})

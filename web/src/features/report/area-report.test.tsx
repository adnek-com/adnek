import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { areaById } from '@/lib/areas'
import { AreaReport } from './area-report'

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn(), Link: () => null }))
vi.mock('./site-toolbar', () => ({ SiteToolbar: () => null }))
vi.mock('./metrics-panel', () => ({ MetricsPanel: () => null }))
vi.mock('./row-actions', () => ({ useRowGestures: () => ({}) }))
const search: { tab?: string } = {}
vi.mock('./site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Shop', kind: 'website', domain: 'shop.test' },
    base: { site_ids: [1], timezone: 'UTC' },
    period: { from: '2026-12-01', to: '2026-12-13' },
    search,
    setSearch: vi.fn(),
  }),
}))

describe('area report paging (WEBB-14)', () => {
  it('starts another tab at the first page, with one query', async () => {
    const limits: number[] = []
    vi.spyOn(api, 'POST').mockImplementation(((_: string, init: { body: { limit: number } }) => {
      limits.push(init.body.limit)
      const rows = Array.from({ length: init.body.limit }, (_, i) => [`/p${i}`, 1, 1])
      return Promise.resolve({
        data: { columns: [{ id: 'page' }, { id: 'visitors' }, { id: 'pageviews' }], rows },
        response: new Response(null, { status: 200 }),
      })
    }) as never)
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const area = areaById('pages')
    if (!area) throw new Error('no pages area')
    const ui = () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <AreaReport area={area} />
        </TooltipProvider>
      </QueryClientProvider>
    )
    const { rerender } = render(ui())
    await userEvent.click(await screen.findByRole('button', { name: 'Load 50 more' }))
    await waitFor(() => expect(limits).toEqual([51, 101]))
    search.tab = 'entry_page'
    rerender(ui())
    await waitFor(() => expect(limits.length).toBe(3))
    // The new tab asks for the first page straight away, never with the old tab's limit.
    expect(limits).toEqual([51, 101, 51])
  })
})

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { TopRows } from './breakdown'

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn() }))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Shop', kind: 'website' },
    base: { site_ids: [1], timezone: 'UTC' },
    period: { from: '2026-12-01', to: '2026-12-13' },
    chips: [],
    setChips: vi.fn(),
    search: {},
  }),
}))

// One error group in two visits with Chrome: 26 errors in one, 1 in the other.
const stats = {
  columns: [{ id: 'browser' }, { id: 'exceptions' }, { id: 'visits' }],
  rows: [
    ['Chrome', 26, 1],
    ['Firefox', 1, 1],
  ],
  totals: { exceptions: 27, visits: 2 },
}

function renderRows(shareOf?: string) {
  vi.spyOn(api, 'POST').mockImplementation((() =>
    Promise.resolve({ data: stats, response: new Response(null, { status: 200 }) })) as never)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <TopRows
          dimension="browser"
          metrics={['exceptions']}
          extraFilters={[]}
          caption="Browsers"
          shareOf={shareOf}
          labels={{ exceptions: 'Errors here' }}
        />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('TopRows share base', () => {
  it('shares a visit dimension by visits by default (other reports unchanged)', async () => {
    const { unmount } = renderRows()
    expect(await screen.findAllByText('50%')).toHaveLength(2)
    unmount()
  })

  it('shares by the given metric and takes header labels (error group detail)', async () => {
    renderRows('exceptions')
    expect(await screen.findByText('96%')).toBeInTheDocument()
    expect(screen.getByText(/^(3\.7|4)%$/)).toBeInTheDocument()
    expect(screen.getByText('Errors here')).toBeInTheDocument()
  })
})

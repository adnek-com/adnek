import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { type FilterChip, parseFilters } from '@/lib/filters'
import { activeSegment, type Segment } from './segments-api'
import { SaveSegmentButton, SegmentsMenu } from './segments-menu'

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const site = vi.hoisted(() => ({
  chips: [] as FilterChip[],
  setSearch: vi.fn(),
  setChips: vi.fn(),
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({ site: { id: 1, name: 'Shop' }, ...site }),
}))

const seg = (id: number, name: string, filter: string, extra: Partial<Segment> = {}): Segment => ({
  id,
  name,
  filter,
  description: '',
  visibility: 'private',
  site_id: 1,
  mine: true,
  editable: true,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  ...extra,
})
const SEGMENTS = [
  seg(1, 'Mobile DACH', 'country==DE,country==AT;device_type==mobile'),
  seg(2, 'Germany', 'country==DE', {
    visibility: 'org',
    site_id: null,
    mine: false,
    editable: false,
  }),
]

function renderWith(ui: React.ReactNode, perms = ['stats:read', 'segments:write']) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1 },
    orgs: [{ id: 1, name: 'Acme', role: 'analyst', permissions: perms }],
  })
  qc.setQueryData(['segments', 1], { segments: SEGMENTS })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>{ui}</TooltipProvider>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  site.chips = []
  vi.clearAllMocks()
})

describe('segments', () => {
  it('recognises the applied segment in any equivalent spelling', () => {
    expect(activeSegment(SEGMENTS, parseFilters('country==DE'))?.id).toBe(2)
    expect(
      activeSegment(
        [seg(3, 'x', 'country==DE,country==AT')],
        parseFilters('country==DE,country==AT'),
      )?.id,
    ).toBe(3)
    expect(activeSegment(SEGMENTS, parseFilters('country==FR'))).toBeUndefined()
    expect(activeSegment(SEGMENTS, [])).toBeUndefined()
  })

  it('applies a saved segment as the f param', async () => {
    renderWith(<SegmentsMenu />)
    await userEvent.click(screen.getByRole('button', { name: 'Segments' }))
    expect(screen.getByRole('menuitem', { name: 'Save as segment…' })).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    await userEvent.click(screen.getByRole('menuitemradio', { name: /Germany/ }))
    expect(site.setSearch).toHaveBeenCalledWith({ f: 'country==DE' })
  })

  it('shows the segment chip only while a segment is applied', () => {
    site.chips = parseFilters('country==DE')
    const { unmount } = renderWith(<SegmentsMenu variant="chip" />)
    expect(
      screen.getByRole('button', { name: 'Segment Germany, change segment' }),
    ).toBeInTheDocument()
    unmount()
    site.chips = parseFilters('country==FR')
    renderWith(<SegmentsMenu variant="chip" />)
    expect(screen.queryByRole('button', { name: /Segment/ })).toBeNull()
  })

  it('saves the current chips as a shared all-sites segment', async () => {
    site.chips = parseFilters('device_type==mobile')
    const post = vi.spyOn(api, 'POST').mockResolvedValue({
      data: seg(9, 'Phones', 'device_type==mobile'),
      response: new Response(null, { status: 201 }),
    } as never)
    renderWith(<SaveSegmentButton />)
    await userEvent.click(screen.getByRole('button', { name: 'Save as segment…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Save as segment' })
    await userEvent.click(screen.getByRole('button', { name: 'Save segment' }))
    expect(await screen.findByText('Enter a name.')).toBeInTheDocument()
    expect(post).not.toHaveBeenCalled()

    await userEvent.type(screen.getByLabelText('Name'), ' Phones ')
    await userEvent.click(screen.getByRole('radio', { name: 'All websites and apps' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Organization' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save segment' }))
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    expect(post).toHaveBeenCalledWith('/api/v1/segments', {
      body: {
        site_id: 1,
        all_sites: true,
        name: 'Phones',
        description: '',
        filter: 'device_type==mobile',
        visibility: 'org',
      },
    })
  })

  it('hides the save button while the chips are a saved segment', () => {
    site.chips = parseFilters('country==DE')
    renderWith(<SaveSegmentButton />)
    expect(screen.queryByRole('button', { name: 'Save as segment…' })).toBeNull()
  })
})

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/lib/api/client'
import { useVisitorsNote } from './metrics-panel'

const ctx = vi.hoisted(() => ({
  site: { id: 1, kind: 'website', timezone: 'UTC' } as Record<string, unknown>,
}))
vi.mock('./site-context', () => ({ useSite: () => ({ site: ctx.site }) }))

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })
const consent = (consented: number, anonymous: number) =>
  vi.spyOn(api, 'POST').mockImplementation((() =>
    ok({
      columns: [
        { id: 'consent', kind: 'dimension', type: 'string' },
        { id: 'visits', kind: 'metric', type: 'number' },
      ],
      rows: [
        ['anonymous', anonymous],
        ['consented', consented],
      ],
    })) as never)

const query = { site_ids: [1], timezone: 'UTC' }
function Note({ period }: { period: { from: string; to: string } }) {
  const note = useVisitorsNote(query, period)
  return note.text ? <p data-inline={String(note.inline)}>{note.text}</p> : null
}
function renderNote(period: { from: string; to: string }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <Note period={period} />
    </QueryClientProvider>,
  )
}

describe('visitors note (U-07)', () => {
  beforeEach(() => {
    ctx.site = { id: 1, kind: 'website', timezone: 'UTC' }
    vi.restoreAllMocks()
  })

  it('explains multi-day visitors with the share of consented visits', async () => {
    const post = consent(25, 75)
    renderNote({ from: '2026-11-01', to: '2026-11-30' })
    // A mix of consented and anonymous visits: shown inline under the strip.
    expect(
      await screen.findByText(
        'Without consent, a visitor is counted once per day. 25% of visits in this period had consent.',
      ),
    ).toHaveAttribute('data-inline', 'true')
    expect(post).toHaveBeenCalledWith('/api/v1/query', {
      body: expect.objectContaining({ metrics: ['visits'], dimensions: ['consent'] }),
    })
  })

  it('stays away on a single day and when every visit had consent', async () => {
    const post = consent(10, 0)
    const { container, unmount } = renderNote({ from: '2026-11-01', to: '2026-11-01' })
    expect(container).toBeEmptyDOMElement()
    expect(post).not.toHaveBeenCalled()
    unmount()
    const all = renderNote({ from: '2026-11-01', to: '2026-11-30' })
    await vi.waitFor(() => expect(post).toHaveBeenCalled())
    await vi.waitFor(() => expect(all.container).toBeEmptyDOMElement())
  })

  it('no consent at all: the note goes in the Visitors ⓘ, not under every strip', async () => {
    consent(0, 40)
    renderNote({ from: '2026-11-01', to: '2026-11-30' })
    expect(
      await screen.findByText(
        'Without consent, a visitor is counted once per day. 0% of visits in this period had consent.',
      ),
    ).toHaveAttribute('data-inline', 'false')
  })

  it('says per launch on apps (in the ⓘ)', () => {
    ctx.site = { id: 2, kind: 'app', timezone: 'UTC' }
    renderNote({ from: '2026-11-01', to: '2026-11-01' })
    expect(
      screen.getByText('Without consent, every app launch counts as a new visitor.'),
    ).toHaveAttribute('data-inline', 'false')
  })
})

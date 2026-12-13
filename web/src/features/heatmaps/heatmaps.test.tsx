import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { frameSrc, type Heatmap, overlayMessage } from './heatmaps-api'
import { HeatmapsPage } from './heatmaps-page'

const nav = vi.hoisted(() => ({ search: {} as Record<string, unknown>, setSearch: vi.fn() }))
vi.mock('@tanstack/react-router', () => ({
  useSearch: () => nav.search,
  Link: ({ children }: { children: React.ReactNode }) => <a href="/settings">{children}</a>,
}))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Shop', kind: 'website', domain: 'shop.example', timezone: 'UTC' },
    base: { site_ids: [1], timezone: 'UTC' },
    period: { from: '2026-10-01', to: '2026-10-31' },
    setSearch: nav.setSearch,
  }),
}))

const heatmap: Heatmap = {
  url: 'https://shop.example/pricing',
  device: 'desktop',
  type: 'click',
  frame_origin: 'https://shop.example',
  views: 40,
  clicks: 10,
  pages: [{ url: 'https://shop.example/pricing', views: 40, clicks: 10 }],
  elements: [{ selector: '#buy', clicks: 7, share: 0.7 }],
  scroll: [
    { depth: 10, views: 40, share: 1 },
    { depth: 20, views: 20, share: 0.5 },
  ],
  points: [{ selector: '#buy', x: 50, y: 40, px: 500, py: 900, n: 7 }],
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <HeatmapsPage />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('heatmaps', () => {
  beforeEach(() => {
    nav.search = {}
    vi.restoreAllMocks()
  })

  it('frames only the origin the API checked and builds the overlay message', () => {
    const ui = 'https://adnek.example'
    expect(frameSrc('https://shop.example/p', 'https://shop.example', ui)).toBe(
      'https://shop.example/p#adnek-heatmap=https%3A%2F%2Fadnek.example',
    )
    expect(frameSrc('https://evil.example/p', 'https://shop.example', ui)).toBeUndefined()
    expect(frameSrc('https://shop.example/p', undefined, ui)).toBeUndefined()
    expect(overlayMessage(heatmap)).toEqual({
      adnek: 'heatmap',
      type: 'click',
      points: [['#buy', 50, 40, 500, 900, 7]],
      scroll: [
        [10, 1],
        [20, 0.5],
      ],
    })
  })

  it('sends the heatmap to the frame only after its handshake from the checked origin', async () => {
    nav.search = { device: 'mobile' }
    const post = vi.spyOn(api, 'POST').mockImplementation((() => ok(heatmap)) as never)
    renderPage()
    expect(await screen.findByText('Most-clicked elements', { selector: 'h2' })).toBeInTheDocument()
    expect(screen.getByText('#buy', { selector: 'code' })).toBeInTheDocument()
    expect(screen.getByText('Top 20 %')).toBeInTheDocument()
    expect(post).toHaveBeenCalledWith('/api/v1/sites/{id}/heatmap', {
      params: { path: { id: 1 } },
      body: expect.objectContaining({ device: 'mobile', type: 'click', from: '2026-10-01' }),
    })
    const frame = screen.getByTitle('Heatmap of shop.example/pricing') as HTMLIFrameElement
    expect(frame.getAttribute('src')).toMatch(/^https:\/\/shop\.example\/pricing#adnek-heatmap=/)
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts allow-same-origin')
    const win = frame.contentWindow as Window
    const send = vi.spyOn(win, 'postMessage').mockImplementation(() => {})
    const ready = (origin: string, source: Window | null) =>
      act(() => {
        dispatchEvent(
          new MessageEvent('message', { data: { adnek: 'heatmap-ready' }, origin, source }),
        )
      })
    ready('https://evil.example', win)
    ready('https://shop.example', window)
    expect(send).not.toHaveBeenCalled()
    ready('https://shop.example', win)
    expect(send).toHaveBeenCalledWith(overlayMessage(heatmap), 'https://shop.example')
  })

  it('shows the tables but no frame for a page off the website’s hosts', async () => {
    vi.spyOn(api, 'POST').mockImplementation((() =>
      ok({ ...heatmap, frame_origin: undefined })) as never)
    renderPage()
    expect(
      await screen.findByText(/This page is not on the domain or an allowed host/),
    ).toBeInTheDocument()
    expect(screen.queryByTitle(/Heatmap of/)).toBeNull()
    expect(screen.getByText('Scroll reach', { selector: 'h2' })).toBeInTheDocument()
  })
})

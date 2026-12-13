import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { MediaPage } from '@/features/media/media-page'
import { api } from '@/lib/api/client'
import { mediaLabel, progressSteps } from '../media/media-api'
import { FormsPage } from './forms-page'

const setSearch = vi.fn()
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Shop', timezone: 'UTC', first_event_at: '2025-01-01T00:00:00Z' },
    period: { from: '2026-03-01', to: '2026-03-31' },
    timezone: 'UTC',
    search: {},
    setSearch,
  }),
}))

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })

const form = {
  form: 'signup',
  page: '/signup',
  views: 200,
  starters: 50,
  start_rate: 25,
  submissions: 20,
  abandons: 30,
  conversion_rate: 40,
  avg_seconds_to_submit: 42,
}
const field = (f: string, position: number, reached: number, drop_offs: number) => ({
  field: f,
  position,
  reached,
  drop_offs,
  drop_off_rate: (100 * drop_offs) / reached,
  avg_seconds: 3,
  avg_hesitation_seconds: null,
  refocuses: 0,
  corrections: 0,
  invalid: 0,
})
const video = {
  media: 'https://cdn.example/v/intro.mp4',
  title: '',
  kind: 'video',
  length_seconds: 120,
  impressions: 10,
  plays: 4,
  play_rate: 40,
  reached_25: 3,
  reached_50: 2,
  reached_75: 1,
  completions: 1,
  completion_rate: 25,
  watch_seconds: 200,
  avg_watch_seconds: 50,
  pauses: 0,
  seeks: 0,
}

function renderPage(node: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>{node}</TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('forms and media', () => {
  beforeEach(() => vi.restoreAllMocks())

  it('lists forms with their rates and opens one by its name', async () => {
    vi.spyOn(api, 'GET').mockImplementation((() => ok({ forms: [form] })) as never)
    renderPage(<FormsPage />)
    const cell = await screen.findByText('signup')
    expect(screen.getByText('40%')).toBeInTheDocument() // conversion rate, a fraction for format.ts
    cell.click()
    expect(setSearch).toHaveBeenCalledWith({ form: 'signup' })
  })

  it('shows a form with its per-field funnel in form order', async () => {
    const get = vi.spyOn(api, 'GET').mockImplementation((() =>
      ok({
        forms: [form],
        fields: [field('email', 0, 50, 5), field('password', 1, 40, 25)],
      })) as never)
    renderPage(<FormsPage form="signup" />)
    await screen.findByText('password')
    const table = screen.getByRole('table', { name: /Fields of signup/ })
    expect(within(table).getByText('25')).toBeInTheDocument() // drop-offs in the password field
    expect(get).toHaveBeenCalledWith('/api/v1/sites/{id}/forms', {
      params: {
        path: { id: 1 },
        query: { from: '2026-03-01', to: '2026-03-31', timezone: 'UTC', form: 'signup' },
      },
    })
  })

  it('names media by title or file and steps the drop-off from every play', async () => {
    expect(mediaLabel(video)).toBe('intro.mp4')
    expect(mediaLabel({ ...video, title: 'Intro' })).toBe('Intro')
    expect(progressSteps(video).map((s) => s.count)).toEqual([4, 3, 2, 1, 1])
    vi.spyOn(api, 'GET').mockImplementation((() => ok({ media: [video] })) as never)
    renderPage(<MediaPage media={video.media} />)
    await screen.findByText('Completed')
    expect(
      screen.getByRole('table', { name: /Plays of intro.mp4 by progress/ }),
    ).toBeInTheDocument()
  })
})

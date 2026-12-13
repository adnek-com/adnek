import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { SaveBar } from '@/components/settings/save-bar'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { OrgPrivacyPane } from './org-privacy-pane'

vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return { ...m, api: { ...m.api, PATCH: vi.fn() } }
})
vi.mock('@/components/ui/toast', () => ({ toast: vi.fn() }))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const off = { cookieless: false, consented: false, user_ids: false }
const org = (cross_site_visitors = off) => ({
  id: 7,
  name: 'Sprona',
  role: 'owner',
  cross_site_visitors,
  controller_confirmed_at: null,
  controller_confirmed_by: null,
  cross_site_paused: [{ site_id: 2, preset: 'cnil' }],
})

function renderPane() {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@sprona.example', name: 'Ana' },
    orgs: [
      {
        id: 7,
        name: 'Sprona',
        role: 'owner',
        visitor_data: false,
        permissions: ['org:read', 'security:manage', 'sites:manage'],
      },
    ],
  })
  qc.setQueryData(['org', 7, 'detail'], org())
  qc.setQueryData(['org', 7, 'members'], { members: [] })
  qc.setQueryData(['sites'], {
    sites: [
      {
        id: 1,
        org_id: 7,
        kind: 'website',
        name: 'sprona.app',
        domain: 'sprona.app',
        cross_site: true,
      },
      { id: 2, org_id: 7, kind: 'app', name: 'Sprona', domain: 'com.sprona.app', cross_site: true },
      { id: 3, org_id: 7, kind: 'group', name: 'Sprona web', domain: '', site_ids: [1] },
    ],
  })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <SaveBar />
          <OrgPrivacyPane />
        </TooltipProvider>
      </QueryClientProvider>
    ),
  })
  render(
    <RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory() })} />,
  )
}

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.setItem('adnek_org', '7')
})

it('turns a mechanism on only with the controller confirmation', async () => {
  const user = userEvent.setup()
  vi.mocked(api.PATCH).mockResolvedValue({
    data: org({ ...off, consented: true }),
    response: { ok: true, status: 200 } as Response,
  } as never)
  renderPane()

  // Websites and apps get an Include switch each (no groups); a pausing preset says so.
  expect(await screen.findByRole('switch', { name: /sprona\.app/ })).toBeChecked()
  expect(screen.getByText('Paused: CNIL exemption')).toBeInTheDocument()
  expect(screen.queryByRole('switch', { name: /Sprona web/ })).not.toBeInTheDocument()

  await user.click(screen.getByRole('switch', { name: /Consented visitors/ }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Confirm this to turn it on.')
  expect(api.PATCH).not.toHaveBeenCalled()

  await user.click(screen.getByRole('checkbox', { name: /belong to one data controller/ }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.PATCH).toHaveBeenCalledWith('/api/v1/orgs/{org_id}', {
      params: { path: { org_id: 7 } },
      body: { cross_site_visitors: { ...off, consented: true }, controller_confirmed: true },
    }),
  )
})

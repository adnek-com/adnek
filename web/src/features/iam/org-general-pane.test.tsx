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
import { OrgGeneralPane } from './org-general-pane'

vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return { ...m, api: { ...m.api, PATCH: vi.fn(), DELETE: vi.fn() } }
})
vi.mock('@/components/ui/toast', () => ({ toast: vi.fn() }))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const ok = (data?: unknown) => ({ data, response: { ok: true, status: 200 } as Response })

function renderPane(role: string, permissions: string[]) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@acme.example', name: 'Ana' },
    orgs: [
      { id: 7, name: 'Acme', role, visitor_data: false, permissions, default_site_profile: 'shop' },
      { id: 8, name: 'Side', role: 'owner', visitor_data: false, permissions },
    ],
  })
  qc.setQueryData(['sites'], { sites: [{ id: 1, org_id: 7, name: 'Shop' }] })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <SaveBar />
          <OrgGeneralPane />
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

it('lets an owner rename the organization and delete it after typing its name', async () => {
  const user = userEvent.setup()
  vi.mocked(api.PATCH).mockResolvedValue(ok({ id: 7, name: 'Acme Inc', role: 'owner' }) as never)
  vi.mocked(api.DELETE).mockResolvedValue(ok() as never)
  renderPane('owner', ['org:read', 'org:manage', 'org:delete'])

  const name = await screen.findByRole('textbox', { name: 'Name' })
  await user.clear(name)
  await user.type(name, 'Acme Inc')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.PATCH).toHaveBeenCalledWith('/api/v1/orgs/{org_id}', {
      params: { path: { org_id: 7 } },
      body: { name: 'Acme Inc' },
    }),
  )

  await user.click(screen.getByRole('button', { name: 'Delete organization…' }))
  const confirm = screen.getByRole('button', { name: 'Delete organization' })
  expect(confirm).toBeDisabled()
  await user.type(screen.getByRole('textbox', { name: /Type “Acme” to confirm/ }), 'Acme')
  await user.click(confirm)
  await waitFor(() =>
    expect(api.DELETE).toHaveBeenCalledWith('/api/v1/orgs/{org_id}', {
      params: { path: { org_id: 7 } },
      body: { confirm_name: 'Acme' },
    }),
  )
  expect(localStorage.getItem('adnek_org')).toBe('8') // switched to the remaining org
})

it('shows the name read-only and no danger zone without org:manage', async () => {
  renderPane('viewer', ['org:read'])
  expect(await screen.findByText('Acme')).toBeInTheDocument()
  expect(screen.queryByRole('textbox', { name: 'Name' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Delete organization…' })).toBeNull()
})

it('shows the default site type for new sites: a select for org:manage, text otherwise', async () => {
  renderPane('owner', ['org:read', 'org:manage'])
  expect(await screen.findByRole('combobox', { name: 'Default site type' })).toHaveTextContent(
    'Online shop',
  )
})

it('shows the default site type read-only without org:manage', async () => {
  renderPane('viewer', ['org:read'])
  expect(await screen.findByText('Online shop')).toBeInTheDocument()
  expect(screen.queryByRole('combobox', { name: 'Default site type' })).toBeNull()
})

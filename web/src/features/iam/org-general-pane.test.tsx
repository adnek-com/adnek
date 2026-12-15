import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { SaveBar } from '@/components/settings/save-bar'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { OrgGeneralPane } from './org-general-pane'

vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return { ...m, api: { ...m.api, PATCH: vi.fn(), DELETE: vi.fn(), POST: vi.fn() } }
})
vi.mock('@/components/ui/toast', () => ({ toast: vi.fn() }))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const ok = (data?: unknown) => ({ data, response: { ok: true, status: 200 } as Response })

function renderPane(role: string, permissions: string[], trash: unknown[] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@acme.example', name: 'Ana' },
    orgs: [
      { id: 7, name: 'Acme', role, visitor_data: false, permissions },
      { id: 8, name: 'Side', role: 'owner', visitor_data: false, permissions },
    ],
  })
  qc.setQueryData(['sites'], { sites: [{ id: 1, org_id: 7, name: 'Shop' }] })
  qc.setQueryData(['org', 7, 'trash'], { sites: trash })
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
  return qc
}

const TRASHED = {
  id: 3,
  org_id: 7,
  name: 'Old blog',
  domain: 'blog.acme.example',
  kind: 'website',
  deleted_at: '2026-12-10T09:00:00Z',
  purge_at: '2027-01-09T09:00:00Z',
}

it('lists the trash for sites:delete and restores a website', async () => {
  const user = userEvent.setup()
  vi.mocked(api.POST).mockResolvedValue({ response: { ok: true, status: 204 } } as never)
  const qc = renderPane('admin', ['org:read', 'org:manage', 'sites:delete'], [TRASHED])
  const trash = await screen.findByRole('region', { name: 'Trash' })
  expect(within(trash).getByText('Old blog')).toBeInTheDocument()
  expect(within(trash).getByText('Website · blog.acme.example')).toBeInTheDocument()
  expect(
    within(trash).getByText('Deleted on Dec 10, 2026, deleted for good on Jan 9, 2027'),
  ).toBeInTheDocument()
  const refetch = vi.spyOn(qc, 'invalidateQueries')
  await user.click(within(trash).getByRole('button', { name: 'Restore' }))
  await waitFor(() =>
    expect(api.POST).toHaveBeenCalledWith('/api/v1/orgs/{org_id}/trash/{id}/restore', {
      params: { path: { org_id: 7, id: 3 } },
    }),
  )
  expect(refetch).toHaveBeenCalledWith({ queryKey: ['sites'] })
  expect(refetch).toHaveBeenCalledWith({ queryKey: ['org', 7, 'trash'] })
})

it('deletes a trashed website permanently after typing its name', async () => {
  const user = userEvent.setup()
  vi.mocked(api.DELETE).mockResolvedValue({ response: { ok: true, status: 204 } } as never)
  const qc = renderPane('admin', ['org:read', 'org:manage', 'sites:delete'], [TRASHED])
  const trash = await screen.findByRole('region', { name: 'Trash' })
  const refetch = vi.spyOn(qc, 'invalidateQueries')
  await user.click(within(trash).getByRole('button', { name: 'Delete permanently…' }))
  const dialog = screen.getByRole('alertdialog', { name: 'Delete Old blog permanently?' })
  const confirm = within(dialog).getByRole('button', { name: 'Delete permanently' })
  expect(confirm).toBeDisabled()
  await user.type(
    within(dialog).getByRole('textbox', { name: /Type “Old blog” to confirm/ }),
    'Old blog',
  )
  await user.click(confirm)
  await waitFor(() =>
    expect(api.DELETE).toHaveBeenCalledWith('/api/v1/sites/{id}', {
      params: { path: { id: 3 } },
      body: { confirm_name: 'Old blog' },
    }),
  )
  await waitFor(() => expect(refetch).toHaveBeenCalledWith({ queryKey: ['org', 7, 'trash'] }))
})

it('hides an empty trash, and the trash without sites:delete', async () => {
  renderPane('admin', ['org:read', 'org:manage', 'sites:delete'])
  expect(await screen.findByRole('textbox', { name: 'Name' })).toBeInTheDocument()
  expect(screen.queryByRole('region', { name: 'Trash' })).toBeNull()
  cleanup()
  renderPane('viewer', ['org:read'], [TRASHED])
  expect(await screen.findByText('Acme')).toBeInTheDocument()
  expect(screen.queryByText('Old blog')).toBeNull()
})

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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, it, vi } from 'vitest'
import { SaveBar } from '@/components/settings/save-bar'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { DataExportPane } from './data-export-pane'

vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return { ...m, api: { ...m.api, PUT: vi.fn() } }
})
vi.mock('@/components/ui/toast', () => ({ toast: vi.fn() }))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const destination = {
  enabled: true,
  endpoint: 'https://s3.example.com',
  bucket: 'raw',
  prefix: 'adnek',
  region: 'eu-central-1',
  access_key_id: 'AK',
  secret_set: true,
  visitor_ids: false,
  created_at: '2026-12-10T08:00:00Z',
  updated_at: '2026-12-10T08:00:00Z',
}

let cache: QueryClient

function renderPane(data: unknown, permissions = ['org:read', 'org:manage']) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  cache = qc
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@sprona.example', name: 'Ana' },
    orgs: [{ id: 7, name: 'Sprona', role: 'admin', visitor_data: false, permissions }],
  })
  qc.setQueryData(['org', 7, 'data-export'], data)
  qc.setQueryData(['sites'], {
    sites: [
      { id: 1, org_id: 7, kind: 'website', name: 'sprona.app', domain: 'sprona.app' },
      { id: 2, org_id: 7, kind: 'app', name: 'Sprona', domain: 'com.sprona.app' },
      { id: 3, org_id: 7, kind: 'group', name: 'Sprona web', domain: '', site_ids: [1] },
    ],
  })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <SaveBar />
          <DataExportPane />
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

it('sets up a bucket: the secret is required the first time and sent once', async () => {
  const user = userEvent.setup()
  vi.mocked(api.PUT).mockResolvedValue({
    data: { destination, sites: [] },
    response: { ok: true, status: 200 } as Response,
  } as never)
  renderPane({ destination: null, sites: [] })

  await user.type(await screen.findByLabelText('Endpoint'), 'https://s3.example.com')
  // Not set up: no status list and nothing to remove.
  expect(screen.queryByText('Websites and apps')).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Remove data export…' })).not.toBeInTheDocument()
  await user.type(screen.getByLabelText('Bucket'), 'raw')
  await user.type(screen.getByLabelText('Access key ID'), 'AK')
  // Without the secret the group can't be saved yet; nothing is sent.
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(api.PUT).not.toHaveBeenCalled()

  await user.type(screen.getByLabelText('Secret access key'), 'top-secret')
  await user.click(screen.getByRole('switch', { name: /Include visitor IDs/ }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.PUT).toHaveBeenCalledWith('/api/v1/orgs/{org_id}/data-export', {
      params: { path: { org_id: 7 } },
      body: {
        enabled: true,
        endpoint: 'https://s3.example.com',
        bucket: 'raw',
        region: undefined,
        prefix: undefined,
        access_key_id: 'AK',
        secret_access_key: 'top-secret',
        visitor_ids: true,
      },
    }),
  )
  // The S3 secret must not stay in memory with the mutation.
  await waitFor(() => expect(cache.getMutationCache().getAll()).toEqual([]))
})

it('shows the latest file per website or app, failures with a word and an icon', async () => {
  renderPane({
    destination,
    sites: [
      {
        site_id: 1,
        last_day: '2026-12-11',
        events: 1200,
        visits: 300,
        last_run_at: '2026-12-13T02:05:00Z',
        ok: false,
        error: 'bucket answered 403 AccessDenied: Access Denied',
        failed_attempts: 3,
      },
    ],
  })
  const group = (await screen.findByRole('heading', { name: 'Websites and apps' })).closest(
    'section',
  ) as HTMLElement
  const g = within(group)
  expect(g.getByText('sprona.app')).toBeInTheDocument()
  expect(g.getByText('Failing')).toBeInTheDocument()
  expect(g.getByText(/AccessDenied/)).toBeInTheDocument()
  expect(g.getByText('Sprona')).toBeInTheDocument() // the app, still waiting for its first file
  expect(g.getByText('No file yet')).toBeInTheDocument()
  expect(g.queryByText('Sprona web')).not.toBeInTheDocument() // groups are never exported
  // The stored secret is never shown; leaving it empty keeps it.
  expect(screen.getByLabelText('Secret access key')).toHaveValue('')
  expect(screen.getByText('Stored encrypted. Leave empty to keep it.')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Remove data export…' })).toBeInTheDocument()
})

it('needs the admin or owner role', async () => {
  renderPane({ destination: null, sites: [] }, ['org:read'])
  expect(await screen.findByText('Data export needs the admin or owner role')).toBeInTheDocument()
})

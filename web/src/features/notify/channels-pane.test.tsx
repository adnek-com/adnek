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
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { ChannelsPane } from './channels-pane'

vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return { ...m, api: { ...m.api, GET: vi.fn(), POST: vi.fn(), PATCH: vi.fn() } }
})
vi.mock('@/components/ui/toast', () => ({ toast: vi.fn() }))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
Element.prototype.scrollIntoView ??= () => {}
Element.prototype.hasPointerCapture ??= () => false
Element.prototype.releasePointerCapture ??= () => {}

const ok = (data?: unknown) => ({ data, response: { ok: true, status: 200 } as Response })

const channel = (id: number, name: string, verified_at: string | null) => ({
  id,
  name,
  kind: 'slack',
  host: 'hooks.slack.com',
  language: 'en',
  used_by: 0,
  created_at: '2026-12-01T00:00:00Z',
  verified_at,
})

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.setItem('adnek_org', '7')
})

it('shows each channel’s verification and verifies one with a successful test', async () => {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@acme.example', name: 'Ana' },
    orgs: [{ id: 7, name: 'Acme', role: 'owner', permissions: ['org:read', 'alerts:write'] }],
  })
  qc.setQueryData(['channels', 7], {
    available: true,
    channels: [channel(1, '#ops', '2026-12-14T10:00:00Z'), channel(2, '#sales', null)],
  })
  vi.mocked(api.POST).mockResolvedValue(ok({ status: 'sent' }) as never)
  vi.mocked(api.GET).mockResolvedValue(
    ok({
      available: true,
      channels: [
        channel(1, '#ops', '2026-12-14T10:00:00Z'),
        channel(2, '#sales', '2026-12-15T10:00:00Z'),
      ],
    }) as never,
  )
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <ChannelsPane />
        </TooltipProvider>
      </QueryClientProvider>
    ),
  })
  render(
    <RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory() })} />,
  )
  expect(await screen.findByText('Verified Dec 14, 2026')).toBeInTheDocument()
  expect(screen.getByText('Not verified')).toBeInTheDocument()
  expect(screen.getByText(/AI clients \(MCP\) can only post to verified channels/)).toBeVisible()

  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: /^Actions for #sales/ }))
  await user.click(await screen.findByRole('menuitem', { name: 'Send test' }))
  await waitFor(() =>
    expect(api.POST).toHaveBeenCalledWith(
      '/api/v1/orgs/{id}/notification-channels/{channelId}/test',
      {
        params: { path: { id: 7, channelId: 2 } },
      },
    ),
  )
  expect(await screen.findByText('Verified Dec 15, 2026')).toBeInTheDocument()
  expect(screen.queryByText('Not verified')).toBeNull()
})

it('rotates a signing secret only after a confirmation and drops it from the mutation cache', async () => {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@acme.example', name: 'Ana' },
    orgs: [{ id: 7, name: 'Acme', role: 'owner', permissions: ['org:read', 'alerts:write'] }],
  })
  const hook = { ...channel(1, 'Hook', null), kind: 'webhook' }
  qc.setQueryData(['channels', 7], { available: true, channels: [hook] })
  vi.mocked(api.PATCH).mockResolvedValue(ok({ channel: hook, secret: 'whsec_new' }) as never)
  vi.mocked(api.GET).mockResolvedValue(ok({ available: true, channels: [hook] }) as never)
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <ChannelsPane />
        </TooltipProvider>
      </QueryClientProvider>
    ),
  })
  render(
    <RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory() })} />,
  )
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: /^Actions for Hook/ }))
  await user.click(await screen.findByRole('menuitem', { name: 'Rotate secret…' }))
  const dialog = await screen.findByRole('alertdialog', { name: 'Rotate the secret of Hook?' })
  expect(api.PATCH).not.toHaveBeenCalled()
  await user.click(within(dialog).getByRole('button', { name: 'Rotate secret' }))
  expect(await screen.findByText('New signing secret')).toBeInTheDocument()
  await waitFor(() => expect(qc.getMutationCache().getAll()).toEqual([]))
})

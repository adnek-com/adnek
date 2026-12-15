import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import type { Site } from '@/lib/api/client'
import { SiteSwitcher } from './site-switcher'

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
Element.prototype.scrollIntoView ??= vi.fn()

vi.mock('@/lib/api/client', async (orig) => ({
  ...(await orig<typeof import('@/lib/api/client')>()),
  api: { GET: vi.fn(() => new Promise(() => {})), POST: vi.fn(() => new Promise(() => {})) },
}))

const SHOP = { id: 1, org_id: 7, name: 'Shop', domain: 'shop.example', kind: 'website' }

async function open(sites: object[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  const org = { id: 7, name: 'Acme', role: 'owner', permissions: ['sites:read', 'sites:create'] }
  qc.setQueryData(['me'], { credential_type: 'session', user: { id: 1 }, orgs: [org] })
  qc.setQueryData(['sites'], { sites })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <SiteSwitcher sites={sites as Site[]} current={sites[0] as Site | undefined} />
      </QueryClientProvider>
    ),
  })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/settings'] }),
  })
  render(<RouterProvider router={router} />)
  await userEvent
    .setup()
    .click(await screen.findByRole('button', { name: /Switch website or app/ }))
}

describe('site switcher', () => {
  it('offers only the add actions without a website or app', async () => {
    await open([])
    expect(await screen.findByText('Add website…')).toBeInTheDocument()
    expect(screen.getByText('Add app…')).toBeInTheDocument()
    expect(screen.queryByPlaceholderText('Find a website or app…')).toBeNull()
    expect(screen.queryByText('Tracking code')).toBeNull()
    expect(screen.queryByText(/^Visitors, /)).toBeNull()
  })

  it('with one lists it without search or visitors header, keeping the tracking code', async () => {
    await open([SHOP])
    expect(await screen.findByText('Tracking code')).toBeInTheDocument()
    expect(screen.queryByPlaceholderText('Find a website or app…')).toBeNull()
    expect(screen.queryByText(/^Visitors, /)).toBeNull()
  })

  it('shows search and the visitors header from five', async () => {
    await open(
      [1, 2, 3, 4, 5].map((id) => ({ ...SHOP, id, name: `Shop ${id}`, domain: `s${id}.example` })),
    )
    expect(await screen.findByPlaceholderText('Find a website or app…')).toBeInTheDocument()
    expect(screen.getByText(/^Visitors, /)).toBeInTheDocument()
  })
})

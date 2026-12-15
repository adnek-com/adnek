import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Site } from '@/lib/api/client'
import { AppPalette } from './app-palette'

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

function open(sites: object[], permissions = ['sites:read', 'sites:create', 'goals:write']) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  const org = { id: 7, name: 'Acme', role: 'owner', permissions }
  qc.setQueryData(['me'], { credential_type: 'session', user: { id: 1 }, orgs: [org] })
  qc.setQueryData(['sites'], { sites })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <AppPalette
          open
          onOpenChange={() => {}}
          sites={sites as Site[]}
          site={sites[0] as Site | undefined}
          onShortcuts={() => {}}
          onToggleLedger={() => {}}
          ledgerHidden={false}
        />
      </QueryClientProvider>
    ),
  })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/settings'] }),
  })
  render(<RouterProvider router={router} />)
}

describe('app palette', () => {
  it('without a website or app offers adding one and no website settings', async () => {
    open([])
    expect(await screen.findByText('Add website')).toBeInTheDocument()
    expect(screen.getByText('Add app')).toBeInTheDocument()
    expect(screen.queryByText(/^Website or app › /)).toBeNull()
    expect(screen.queryByText('New goal')).toBeNull()
  })

  it('hides the add actions without sites:create', async () => {
    open([], ['sites:read'])
    expect(await screen.findByText('Organization › Members')).toBeInTheDocument()
    expect(screen.queryByText('Add website')).toBeNull()
    expect(screen.queryByText('Add app')).toBeNull()
  })

  it('with a website lists its settings and actions', async () => {
    open([SHOP])
    expect(await screen.findByText('Shop › General')).toBeInTheDocument()
    expect(screen.getByText('New goal')).toBeInTheDocument()
  })
})

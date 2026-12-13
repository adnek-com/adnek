import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { type ChannelRule, moveRule, ruleError, ruleSummary } from './channels-api'
import { CustomChannelsPane } from './custom-channels-pane'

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

const influencer: ChannelRule = {
  name: 'Influencer',
  conditions: [{ field: 'utm_medium', op: 'eq', value: 'influencer' }],
}
const newsletter: ChannelRule = {
  name: 'Newsletter',
  conditions: [
    { field: 'referrer_host', op: 'ends_with', value: '.substack.com' },
    { field: 'channel', op: 'eq', value: 'other_websites' },
  ],
}

function renderPane(permissions: string[]) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1, email: 'ana@sprona.example', name: 'Ana' },
    orgs: [{ id: 7, name: 'Sprona', role: 'admin', visitor_data: false, permissions }],
  })
  qc.setQueryData(['channel-rules', 7], { rules: [influencer, newsletter] })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <CustomChannelsPane />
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

describe('custom channel rules', () => {
  it('reads conditions in words and checks them like the API', () => {
    expect(ruleSummary(newsletter)).toBe(
      'Referrer ends with .substack.com · Channel is Other websites',
    )
    expect(ruleError({ name: ' ', conditions: influencer.conditions })).toBe('Enter a name.')
    expect(ruleError({ name: 'x', conditions: [] })).toBe('Add at least one condition.')
    expect(
      ruleError({ name: 'x', conditions: [{ field: 'utm_source', op: 'eq', value: ' ' }] }),
    ).toBe('Enter a value for every condition.')
    expect(ruleError(influencer)).toBeUndefined()
  })

  it('moves a rule within bounds', () => {
    const a = [influencer, newsletter]
    expect(moveRule(a, 1, 0)).toEqual([newsletter, influencer])
    expect(moveRule(a, 0, -1)).toBe(a)
    expect(moveRule(a, 1, 2)).toBe(a)
  })
})

it('lists the rules in order and appends a new one', async () => {
  const user = userEvent.setup()
  vi.mocked(api.PUT).mockImplementation((async (_path: string, init: { body: unknown }) => ({
    data: init.body,
    response: { ok: true, status: 200 } as Response,
  })) as never)
  renderPane(['org:read', 'org:manage'])

  const names = await screen.findAllByText(/^(Influencer|Newsletter)$/)
  expect(names.map((n) => n.textContent)).toEqual(['Influencer', 'Newsletter'])
  expect(
    screen.getByText('Referrer ends with .substack.com · Channel is Other websites'),
  ).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'New rule' }))
  await user.click(screen.getByRole('button', { name: 'Create rule' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Enter a name.')
  expect(api.PUT).not.toHaveBeenCalled()

  await user.type(screen.getByRole('textbox', { name: 'Name' }), ' Paid social ')
  await user.type(screen.getByRole('textbox', { name: 'Condition 1 value' }), 'cpc')
  await user.click(screen.getByRole('button', { name: 'Create rule' }))
  await waitFor(() =>
    expect(api.PUT).toHaveBeenCalledWith('/api/v1/orgs/{id}/channel-rules', {
      params: { path: { id: 7 } },
      body: {
        rules: [
          influencer,
          newsletter,
          { name: 'Paid social', conditions: [{ field: 'utm_medium', op: 'eq', value: 'cpc' }] },
        ],
      },
    }),
  )
})

it('is read-only without org:manage', async () => {
  renderPane(['org:read'])
  expect(await screen.findByText('Influencer')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'New rule' })).not.toBeInTheDocument()
})

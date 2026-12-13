import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api, type Site } from '@/lib/api/client'
import type { SiteGroup } from '../sites/groups-api'
import { GroupFunnelSheet } from './group-funnel-builder'

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const group = {
  id: 3,
  org_id: 1,
  name: 'Acme',
  site_ids: [1, 2],
  sharing: { cookieless: true, consented: false, user_ids: false },
  conflicts: [],
  hosts: [],
  created_at: '2026-01-01T00:00:00Z',
  controller_confirmed_at: '2026-01-01T00:00:00Z',
  controller_confirmed_by: 1,
} as SiteGroup
const members = [
  { id: 1, org_id: 1, name: 'Acme Blog', timezone: 'UTC' },
  { id: 2, org_id: 1, name: 'Acme Shop', timezone: 'UTC' },
] as Site[]

function renderSheet() {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['goals', 1], { goals: [] })
  qc.setQueryData(['goals', 2], {
    goals: [{ id: 7, site_id: 2, name: 'Purchase', archived: false }],
  })
  render(
    <QueryClientProvider client={qc}>
      <GroupFunnelSheet group={group} members={members} onClose={() => {}} onSaved={() => {}} />
    </QueryClientProvider>,
  )
}

describe('GroupFunnelSheet', () => {
  let post: ReturnType<typeof vi.spyOn>
  beforeEach(() => {
    post = vi.spyOn(api, 'POST').mockResolvedValue({
      data: { steps: [] },
      response: new Response(null, { status: 200 }),
    } as never)
  })

  it('starts on two members, says what it counts and validates on submit', async () => {
    renderSheet()
    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByText('Counts people across Acme.')).toBeInTheDocument()
    expect(within(dialog).getByText('Estimated across sites, same day only')).toBeInTheDocument()
    expect(
      within(dialog).getByText(
        'With cookieless sharing only, steps on different sites join only on the same day.',
      ),
    ).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: 'Step 1 site' })).toHaveTextContent('Acme Blog')
    expect(screen.getByRole('combobox', { name: 'Step 2 site' })).toHaveTextContent('Acme Shop')
    await userEvent.click(screen.getByRole('button', { name: 'Create funnel' }))
    expect(await screen.findByText('Enter a name.')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByLabelText('Name')).toHaveFocus())
    expect(post).not.toHaveBeenCalledWith(
      '/api/v1/site-groups/{groupId}/funnels',
      expect.anything(),
    )
  })

  it('reorders steps with the buttons and Alt+↓, announces it and keeps focus on the row', async () => {
    renderSheet()
    await userEvent.click(screen.getByRole('button', { name: 'Move step 1 down' }))
    expect(screen.getByRole('combobox', { name: 'Step 1 site' })).toHaveTextContent('Acme Shop')
    expect(screen.getByText('Step 1 moved to position 2.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Move step 2 down' })).toHaveFocus()
    await userEvent.keyboard('{Alt>}{ArrowUp}{/Alt}')
    expect(screen.getByRole('combobox', { name: 'Step 1 site' })).toHaveTextContent('Acme Blog')
    await userEvent.click(screen.getByRole('button', { name: 'Add step' }))
    expect(screen.getByRole('combobox', { name: 'Step 3 site' })).toHaveTextContent('Acme Shop')
  })

  it('starts every step on any page and keeps at least two steps', async () => {
    renderSheet()
    expect(screen.getByRole('combobox', { name: 'Step 1 type' })).toHaveTextContent('Any page')
    expect(screen.getAllByRole('button', { name: /Remove step/ })[0]).toHaveAttribute(
      'aria-disabled',
      'true',
    )
  })
})

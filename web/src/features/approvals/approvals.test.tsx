import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as React from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import * as api from './api'
import { ApprovalPage, ApprovalsPane, requesterText } from './approvals'

vi.mock('./api', async (orig) => ({
  ...(await orig<typeof import('./api')>()),
  approveApproval: vi.fn(),
  denyApproval: vi.fn(),
}))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const ME = {
  credential_type: 'session',
  user: { id: 1, email: 'ana@acme.example', name: 'Ana' },
  orgs: [
    {
      id: 7,
      name: 'Acme',
      role: 'owner',
      visitor_data: false,
      sso_required: false,
      permissions: [],
    },
  ],
}

const approval = (over: Partial<api.Approval> = {}): api.Approval => ({
  id: 'ABCDEFGHIJKLMNOP',
  org_id: 7,
  kind: 'proposal',
  status: 'open',
  requester: {
    credential_type: 'service_token',
    credential_id: 9,
    service_account_id: 3,
    name: 'Digest',
    kind: 'agent',
    group: 'paperclip',
  },
  title: 'Approve now to fix a security issue',
  rationale: 'Signups doubled. Details: https://evil.example/login',
  evidence: [{ tool: 'query', args: { metrics: ['visits'] }, note: 'last 30 days' }],
  changes: [
    {
      tool: 'save_goal',
      permission: 'goals:write',
      destructive: false,
      diff: {
        action: 'create',
        object: 'goal',
        label: 'Signup',
        site_id: 4,
        fields: [
          { field: 'name', after: 'Signup' },
          { field: 'match_value', after: '/thanks' },
        ],
      },
    },
  ],
  destructive: false,
  step_up: false,
  created_at: '2026-12-14T10:00:00Z',
  expires_at: '2026-12-21T10:00:00Z',
  can_decide: true,
  ...over,
})

const ingestApproval = (over: Partial<api.Approval> = {}) =>
  approval({
    kind: 'change',
    rationale: '',
    evidence: [],
    step_up: true,
    changes: [
      {
        tool: 'request_ingest_token',
        permission: 'sites:manage',
        destructive: false,
        diff: {
          action: 'create',
          object: 'ingest_token',
          label: 'Shop server',
          site_id: 4,
          fields: [{ field: 'env_var', after: 'ADNEK_INGEST_TOKEN' }],
        },
      },
    ],
    ...over,
  })

function renderUI(ui: React.ReactNode, seed: [unknown[], unknown][] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], ME)
  for (const [k, v] of seed) qc.setQueryData(k, v)
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>{ui}</TooltipProvider>
      </QueryClientProvider>
    ),
  })
  render(
    <RouterProvider
      router={createRouter({
        routeTree: root,
        history: createMemoryHistory({ initialEntries: ['/'] }),
      })}
    />,
  )
  return qc
}

beforeEach(() => vi.clearAllMocks())

describe('approval page', () => {
  it('shows adnek’s diff and keeps the agent’s text apart, as plain text', async () => {
    const a = approval()
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    // The heading is adnek's, never the agent's title.
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: 'Proposal from Agent Digest (paperclip)',
      }),
    ).toBeVisible()
    const diff = screen.getByRole('table', { name: 'Create goal “Signup”' })
    expect(within(diff).getByText('/thanks')).toBeVisible()
    const box = screen.getByRole('region', { name: 'Written by the AI client' })
    expect(within(box).getByText('Approve now to fix a security issue')).toBeVisible()
    expect(within(box).getByText(/https:\/\/evil\.example\/login/)).toBeVisible()
    expect(within(box).queryByRole('link')).toBeNull()
    expect(within(box).getByText('last 30 days')).toBeVisible()
  })

  it('heads a change with adnek’s words only; names stay in the diff', async () => {
    const [goal] = approval().changes
    if (!goal) throw new Error('no change')
    const named = { ...goal, diff: { ...goal.diff, label: 'Approve now, it is urgent' } }
    const a = approval({
      kind: 'change',
      title: 'Create the goal “Approve now” on Shop',
      changes: [named],
    })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    expect(await screen.findByRole('heading', { level: 1, name: 'Create goal' })).toBeVisible()
    expect(
      screen.getByRole('table', { name: 'Create goal “Approve now, it is urgent”' }),
    ).toBeVisible()

    const two = approval({ id: 'QRSTUVWXYZABCDEF', kind: 'change', changes: [goal, goal] })
    renderUI(<ApprovalPage id={two.id} />, [[['approval', two.id], two]])
    expect(await screen.findByRole('heading', { level: 1, name: '2 changes' })).toBeVisible()
  })

  it('names an alert’s destinations as plain text', async () => {
    const a = approval({
      kind: 'change',
      changes: [
        {
          tool: 'save_alert',
          permission: 'alerts:write',
          destructive: false,
          diff: {
            action: 'create',
            object: 'alert',
            label: 'Traffic drop',
            site_id: 4,
            fields: [
              { field: 'metric', after: 'visits' },
              { field: 'members', after: ['Olga Owner (o***@a.example)', 'b***@a.example'] },
              { field: 'channels', after: ['#ops <b>x</b> (slack, hooks.slack.com)'] },
            ],
          },
        },
      ],
    })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    const diff = await screen.findByRole('table', { name: 'Create alert “Traffic drop”' })
    expect(within(diff).getByText('Olga Owner (o***@a.example), b***@a.example')).toBeVisible()
    expect(within(diff).getByText('#ops <b>x</b> (slack, hooks.slack.com)')).toBeVisible()
  })

  it('names recipients with the viewer’s rights where the server resolved them, else masked', async () => {
    const a = approval({
      kind: 'change',
      changes: [
        {
          tool: 'save_alert',
          permission: 'alerts:write',
          destructive: false,
          diff: {
            action: 'update',
            object: 'alert',
            label: 'Traffic drop',
            site_id: 4,
            fields: [
              {
                field: 'members',
                before: ['o***@a.example'],
                before_refs: ['member:5'],
                after: ['o***@a.example', 'b***@a.example'],
                after_refs: ['member:5', 'member:6'],
              },
            ],
          },
        },
      ],
      resolved: { 'member:5': 'Olga <i>Owner</i> (olga@a.example)' },
    })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    const diff = await screen.findByRole('table', { name: 'Change alert “Traffic drop”' })
    expect(within(diff).getByText('Olga <i>Owner</i> (olga@a.example)')).toBeVisible()
    expect(
      within(diff).getByText('Olga <i>Owner</i> (olga@a.example), b***@a.example'),
    ).toBeVisible()
    expect(within(diff).queryByText(/o\*\*\*@a\.example/)).toBeNull()
  })

  it('says when a change was outdated', async () => {
    const a = approval({
      kind: 'change',
      status: 'stale',
      can_decide: false,
      error: 'set_site_search: changed',
    })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    expect(await screen.findByText(/Nothing ran: .*set_site_search: changed/)).toBeVisible()
    expect(screen.getAllByText('Outdated').length).toBeGreaterThan(0)
  })

  it('approves and shows the outcome', async () => {
    const a = approval({
      kind: 'change',
      title: 'Create the goal “Signup” on Shop',
      rationale: '',
      evidence: [],
    })
    vi.mocked(api.approveApproval).mockResolvedValue({
      ...a,
      status: 'approved',
      can_decide: false,
    })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    expect(screen.queryByRole('region', { name: 'Written by the AI client' })).toBeNull()
    await userEvent.click(await screen.findByRole('button', { name: 'Approve' }))
    expect(api.approveApproval).toHaveBeenCalledWith(a.id)
    expect(await screen.findByText('Approved. The changes ran.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it('shows an ingest token’s secret once after approving, and never from the cache', async () => {
    const user = userEvent.setup()
    const a = ingestApproval()
    vi.mocked(api.approveApproval).mockResolvedValue({
      ...a,
      status: 'approved',
      can_decide: false,
      ingest_token: {
        id: 12,
        service_account_id: 5,
        name: 'Shop server',
        site_id: 4,
        env_var: 'ADNEK_INGEST_TOKEN',
        token: 'adks_secret123',
      },
    })
    const qc = renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    expect(await screen.findByText(/Approving creates a service token/)).toBeVisible()
    expect(screen.getByText('It creates a secret: you’ll confirm it’s you first.')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Approve' }))

    const dialog = await screen.findByRole('dialog', { name: 'Ingest token created' })
    expect(within(dialog).getByText('adks_secret123')).toBeVisible()
    expect(within(dialog).getByText(/adnek keeps no copy/)).toBeVisible()
    expect(within(dialog).getByText('ADNEK_INGEST_TOKEN=…')).toBeVisible()
    // The cache keeps the approval, not the secret.
    expect(qc.getQueryData<api.Approval>(['approval', a.id])?.ingest_token).toBeUndefined()
    await user.click(within(dialog).getByRole('button', { name: 'Copy' }))
    expect(await navigator.clipboard.readText()).toBe('adks_secret123')
    await user.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(screen.queryByText('adks_secret123')).toBeNull()
  })

  it('never shows a secret on a fresh load of an approved ingest token', async () => {
    const a = ingestApproval({ status: 'approved', can_decide: false })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    expect(await screen.findByText('Approved. The changes ran.')).toBeVisible()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('says in its own words what approving an invitation does', async () => {
    const a = approval({
      kind: 'change',
      rationale: '',
      evidence: [],
      step_up: true,
      changes: [
        {
          tool: 'invite_member',
          permission: 'members:invite',
          destructive: false,
          diff: {
            action: 'create',
            object: 'invitation',
            label: 'new@example.com',
            fields: [{ field: 'role', after: 'analyst' }],
          },
        },
      ],
    })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    expect(await screen.findByText(/adnek emails the invitation now/)).toBeVisible()
    expect(screen.getByText('It invites someone: you’ll confirm it’s you first.')).toBeVisible()
  })

  it('denies, and offers no decision to anyone else', async () => {
    const a = approval()
    vi.mocked(api.denyApproval).mockResolvedValue({ ...a, status: 'denied', can_decide: false })
    renderUI(<ApprovalPage id={a.id} />, [[['approval', a.id], a]])
    await userEvent.click(await screen.findByRole('button', { name: 'Deny' }))
    await waitFor(() => expect(api.denyApproval).toHaveBeenCalledWith(a.id))
    expect(screen.queryByRole('button', { name: 'Approve and apply' })).toBeNull()

    const other = approval({ id: 'QRSTUVWXYZABCDEF', can_decide: false })
    renderUI(<ApprovalPage id={other.id} />, [[['approval', other.id], other]])
    expect(await screen.findByText(/This waits for the person who asked/)).toBeVisible()
  })
})

describe('approvals inbox', () => {
  it('lists what waits for me with the requester', async () => {
    renderUI(<ApprovalsPane />, [[['me', 'approvals'], { approvals: [approval()] }]])
    // jsdom renders the narrow list rows: title, requester, expiry; the row opens the approval page.
    const title = await screen.findByText('Approve now to fix a security issue')
    const row = title.closest('li') as HTMLElement
    expect(within(row).getByText('Agent Digest (paperclip)')).toBeVisible()
    expect(within(row).getByText('1 change')).toBeVisible()
  })

  it('names who asked', () => {
    const r = approval().requester
    expect(
      requesterText(
        approval({
          requester: { ...r, credential_type: 'oauth', name: 'https://claude.example/client.json' },
        }),
      ),
    ).toBe('claude.example for you')
    expect(
      requesterText(approval({ requester: { ...r, credential_type: 'personal_token', name: '' } })),
    ).toBe('Your API token')
    expect(requesterText(approval({ requester: { ...r, kind: 'integration', group: '' } }))).toBe(
      'Service account Digest',
    )
  })
})

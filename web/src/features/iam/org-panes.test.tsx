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
import { useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SaveBar } from '@/components/settings/save-bar'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { toast } from '@/components/ui/toast'
import { TooltipProvider } from '@/components/ui/tooltip'
import { ApiError } from '@/lib/api/client'
import * as api from './api'
import { emailsError, InviteDialog, splitEmails } from './invite-dialog'
import { MembersPane } from './members'
import { PoliciesPane } from './policies'
import { withReauth } from './reauth'
import { ReauthGate } from './reauth-dialog'
import { ServiceAccountsPane } from './service-accounts'

vi.mock('./api', async (orig) => ({
  ...(await orig<typeof import('./api')>()),
  updateMember: vi.fn(),
  createInvitation: vi.fn(),
  updatePolicy: vi.fn(),
  deleteServiceAccount: vi.fn(),
  revokeServiceToken: vi.fn(),
  reauthWithPassword: vi.fn(),
  removeMember: vi.fn(),
  updateServiceAccount: vi.fn(),
}))
vi.mock('@/components/ui/toast', () => ({ toast: vi.fn() }))

// Radix measures with ResizeObserver and scrolls/captures pointers, which jsdom lacks.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
Element.prototype.scrollIntoView ??= () => {}
Element.prototype.hasPointerCapture ??= () => false
Element.prototype.releasePointerCapture ??= () => {}

const ORG = {
  id: 7,
  name: 'Acme',
  role: 'owner',
  visitor_data: false,
  sso_required: false,
  permissions: [
    'org:read',
    'members:read',
    'members:manage',
    'service_accounts:manage',
    'security:manage',
    'stats:read',
  ],
}
const ME = {
  credential_type: 'session',
  user: { id: 1, email: 'ana@acme.example', name: 'Ana', totp: true, passkeys: false },
  orgs: [ORG],
}
const member = (over: Partial<api.Member>): api.Member => ({
  user_id: 2,
  name: 'Jonas Weber',
  email: 'jonas@acme.example',
  email_verified: true,
  role: 'viewer',
  disabled: false,
  mfa: false,
  joined_at: '2026-11-01T00:00:00Z',
  last_login_at: null,
  site_grants: [],
  visitor_data: false,
  ...over,
})
const MEMBERS = [
  member({ user_id: 1, name: 'Ana', email: 'ana@acme.example', role: 'owner', mfa: true }),
  member({}),
]
const INVITE: api.Invitation = {
  id: 5,
  email: 'sam@partner.example',
  role: 'viewer',
  delivery: 'link',
  invited_by: 1,
  created_at: '2026-12-01T00:00:00Z',
  expires_at: new Date(Date.now() + 5 * 86_400_000 - 1000).toISOString(),
  site_grants: [],
  visitor_data: false,
}
const ROLES = ['owner', 'admin', 'analyst', 'viewer', 'member', 'billing'].map((id) => ({
  id,
  level: 'org',
  description: `${id} role.`,
  permissions: id === 'owner' ? ORG.permissions : ['org:read'],
  visitor_data_adds: [],
}))
const POLICY: api.Policy = {
  mfa_required: false,
  session_idle_minutes: 60,
  session_max_hours: 24,
  token_max_days: 90,
  allow_non_expiring_tokens: false,
  mcp_enabled: true,
  mcp_scope_ceiling: ['stats:read'],
}

function renderPane(ui: React.ReactNode, url = '/', seed: [unknown[], unknown][] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], ME)
  qc.setQueryData(['sites'], { sites: [] })
  qc.setQueryData(['roles'], { roles: ROLES })
  qc.setQueryData(['org', 7, 'members'], { members: MEMBERS })
  qc.setQueryData(['org', 7, 'invitations'], { invitations: [INVITE] })
  qc.setQueryData(['org', 7, 'policies'], POLICY)
  for (const [k, v] of seed) qc.setQueryData(k, v)
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          {/* Save/Discard live only in the SaveBar (v3 §2.10). */}
          <SaveBar />
          {ui}
        </TooltipProvider>
      </QueryClientProvider>
    ),
  })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: [url] }),
  })
  render(<RouterProvider router={router} />)
  return qc
}

beforeEach(() => vi.clearAllMocks())

describe('Members (settings.md §4, §7)', () => {
  it('lists invitations as rows with a badge and filters by status with counts', async () => {
    renderPane(<MembersPane />)
    expect(await screen.findByText('Jonas Weber')).toBeInTheDocument()
    expect(screen.getByText('sam@partner.example')).toBeInTheDocument()
    expect(screen.getByText('Invited')).toBeInTheDocument()
    expect(screen.getByText('You')).toBeInTheDocument()
    expect(screen.getByText(/by Ana · expires in 5 days/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('radio', { name: 'Invited 1' }))
    expect(screen.queryByText('Jonas Weber')).toBeNull()
    expect(screen.getByRole('radio', { name: 'All 3' })).toBeInTheDocument()
  })

  it('opens filtered on ?status=invited (the old Invitations URL)', async () => {
    renderPane(<MembersPane />, '/?status=invited')
    expect(await screen.findByText('sam@partner.example')).toBeInTheDocument()
    expect(screen.queryByText('Jonas Weber')).toBeNull()
  })

  it('changes a role inline, announces it and offers Undo', async () => {
    vi.mocked(api.updateMember).mockResolvedValue()
    renderPane(<MembersPane />)
    const user = userEvent.setup()
    // Not for yourself: the owner row (you) has no pop-up.
    expect(screen.queryByRole('combobox', { name: 'Role of Ana' })).toBeNull()
    await user.click(await screen.findByRole('combobox', { name: 'Role of Jonas Weber' }))
    await user.click(await screen.findByRole('option', { name: 'Analyst' }))
    await waitFor(() => expect(api.updateMember).toHaveBeenCalledWith(7, 2, { role: 'analyst' }))
    await waitFor(() =>
      expect(vi.mocked(toast).mock.calls[0]?.[0]).toMatchObject({
        title: 'Jonas Weber is now an Analyst',
      }),
    )
    expect(screen.getByText('Jonas Weber is now an Analyst', { selector: 'p' })).toHaveAttribute(
      'aria-live',
      'polite',
    )
    vi.mocked(toast).mock.calls[0]?.[0].action?.onClick()
    await waitFor(() => expect(api.updateMember).toHaveBeenLastCalledWith(7, 2, { role: 'viewer' }))
  })

  it('disables a member from the row menu, says what it does and offers Undo', async () => {
    vi.mocked(api.updateMember).mockResolvedValue()
    renderPane(<MembersPane />)
    const user = userEvent.setup()
    // Not for yourself.
    await user.click(await screen.findByRole('button', { name: 'Actions for Ana' }))
    expect(await screen.findByRole('menuitem', { name: /Leave/ })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Disable' })).toBeNull()
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Actions for Jonas Weber' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Disable' }))
    await waitFor(() => expect(api.updateMember).toHaveBeenCalledWith(7, 2, { disabled: true }))
    await waitFor(() =>
      expect(vi.mocked(toast).mock.calls[0]?.[0]).toMatchObject({
        title: 'Jonas Weber is disabled',
        description: expect.stringMatching(/Signed out everywhere/),
      }),
    )
    vi.mocked(toast).mock.calls[0]?.[0].action?.onClick()
    await waitFor(() =>
      expect(api.updateMember).toHaveBeenLastCalledWith(7, 2, { disabled: false }),
    )
  })

  it('shows disabled members with a badge, Enable, and not under Active', async () => {
    renderPane(<MembersPane />, '/', [
      [['org', 7, 'members'], { members: [MEMBERS[0], member({ disabled: true })] }],
    ])
    const user = userEvent.setup()
    expect(await screen.findByText('Disabled')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Actions for Jonas Weber' }))
    expect(await screen.findByRole('menuitem', { name: 'Enable' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('radio', { name: 'Active 1' }))
    expect(screen.queryByText('Jonas Weber')).toBeNull()
  })

  it('opens the invite flow from ⌘K (?action=invite)', async () => {
    renderPane(<MembersPane />, '/?action=invite')
    expect(await screen.findByRole('dialog', { name: 'Invite people to Acme' })).toBeInTheDocument()
  })

  it('shows the no-access state without members:read', async () => {
    renderPane(<MembersPane />, '/', [[['me'], { ...ME, orgs: [{ ...ORG, permissions: [] }] }]])
    expect(await screen.findByText('Members needs the admin or owner role')).toBeInTheDocument()
    expect(screen.getByText('Members are visible to admins and owners.')).toBeInTheDocument()
  })
})

describe('Invite people', () => {
  it('splits pasted addresses, validates and reports per address (sent or link)', async () => {
    vi.mocked(api.createInvitation)
      .mockResolvedValueOnce({ invitation: { ...INVITE, id: 8, email: 'a@x.example' } })
      .mockResolvedValueOnce({
        invitation: { ...INVITE, id: 9, email: 'b@x.example' },
        invite_url: 'https://adnek.example/invite?token=t',
      })
    const onClose = vi.fn()
    renderPane(<InviteDialog org={ORG} onClose={onClose} />)
    const user = userEvent.setup()
    const input = await screen.findByRole('textbox', { name: 'Email addresses' })
    await user.click(input)
    await user.paste('a@x.example\nb@x.example, nope')
    expect(screen.getByRole('list', { name: 'Addresses to invite' }).children).toHaveLength(3)
    await user.click(screen.getByRole('button', { name: 'Invite 3 people' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Check nope.')
    await user.click(screen.getByRole('button', { name: 'Remove nope' }))
    await user.click(screen.getByRole('button', { name: 'Invite 2 people' }))
    expect(await screen.findByRole('heading', { name: 'Invitations ready' })).toBeInTheDocument()
    expect(api.createInvitation).toHaveBeenCalledWith(7, {
      email: 'a@x.example',
      role: 'viewer',
      visitor_data: false,
      site_grants: undefined,
    })
    expect(screen.getByText('Sent')).toBeInTheDocument()
    expect(screen.getByText('https://adnek.example/invite?token=t')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(onClose).toHaveBeenCalledWith(2, 8)
  })

  it('email helpers', () => {
    expect(splitEmails(' a@b.co;c@d.co\n e@f.co ')).toEqual(['a@b.co', 'c@d.co', 'e@f.co'])
    expect(emailsError([])).toMatch(/at least one/)
    expect(emailsError(['x'])).toMatch(/Check x/)
    expect(emailsError(Array.from({ length: 21 }, (_, i) => `u${i}@a.co`))).toMatch(/at most 20/)
    expect(emailsError(['a@b.co'])).toBeUndefined()
  })
})

function Harness({ action }: { action: () => Promise<unknown> }) {
  const [done, setDone] = useState(false)
  return (
    <Dialog open>
      <DialogContent>
        <ReauthGate>
          <DialogTitle>Original step</DialogTitle>
          <DialogDescription>What the step does.</DialogDescription>
          <button type="button" onClick={() => void action().then(() => setDone(true))}>
            Run
          </button>
          {done && <p>Finished</p>}
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

describe('Reauthentication as a step', () => {
  it('confirms inside the same dialog, then continues the original action', async () => {
    let fresh = false
    vi.mocked(api.reauthWithPassword).mockImplementation(async () => {
      fresh = true
      return { status: 'authenticated' }
    })
    const action = () =>
      withReauth(async () => {
        if (!fresh) throw new ApiError(401, 'confirm', 'reauth_required')
      })
    renderPane(<Harness action={action} />, '/', [
      [['me'], { ...ME, user: { ...ME.user, totp: false, has_password: true } }],
    ])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Run' }))
    expect(await screen.findByText('Confirm it’s you')).toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    // The visible step names the dialog; the hidden original step gives up its title/description ids.
    const dialog = screen.getByRole('dialog', { name: 'Confirm it’s you' })
    expect(dialog).toHaveAccessibleDescription(/needs a recent sign-in/)
    expect(
      document.querySelectorAll(`[id="${dialog.getAttribute('aria-labelledby')}"]`),
    ).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Run' })).toBeNull()
    await user.type(screen.getByLabelText('Password'), 'secret')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Finished')).toBeInTheDocument()
    expect(screen.queryByText('Confirm it’s you')).toBeNull()
    expect(screen.getByRole('dialog', { name: 'Original step' })).toHaveAccessibleDescription(
      'What the step does.',
    )
  })
})

describe('Security policies', () => {
  it('saves one form group with the stored values of the others', async () => {
    vi.mocked(api.updatePolicy).mockImplementation(async (_, p) => p)
    renderPane(<PoliciesPane />)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('switch', { name: /Require 2-step verification/ }))
    const idle = screen.getByRole('spinbutton', { name: 'Sign out after inactivity' })
    await user.clear(idle)
    await user.type(idle, '5')
    expect(idle).toHaveAttribute('aria-invalid', 'true')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(api.updatePolicy).not.toHaveBeenCalled()
    await user.type(idle, '0')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(api.updatePolicy).toHaveBeenCalledWith(7, {
        ...POLICY,
        mfa_required: true,
        session_idle_minutes: 50,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull())
  })

  it('sets the MCP scope ceiling by area', async () => {
    vi.mocked(api.updatePolicy).mockImplementation(async (_, p) => p)
    renderPane(<PoliciesPane />)
    const user = userEvent.setup()
    const reports = await screen.findByRole('checkbox', { name: 'Reports' })
    expect(reports).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Visitor data' })).not.toBeChecked()
    await user.click(screen.getByRole('checkbox', { name: 'Visitor data' }))
    expect(reports).toBeDisabled() // visitor data includes reports
    await user.click(screen.getByRole('checkbox', { name: 'Configuration' }))
    await user.click(screen.getByRole('checkbox', { name: 'Organization state' }))
    await user.click(screen.getByRole('checkbox', { name: 'Delete websites and apps' }))
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(api.updatePolicy).toHaveBeenCalledWith(7, {
        ...POLICY,
        mcp_scope_ceiling: [
          'stats:read',
          'visits:read',
          'config:write',
          'sites:delete',
          'members:read',
          'audit:read',
        ],
      }),
    )
  })

  it('keeps data classes from AI clients', async () => {
    vi.mocked(api.updatePolicy).mockImplementation(async (_, p) => p)
    renderPane(<PoliciesPane />)
    const user = userEvent.setup()
    const errors = await screen.findByRole('checkbox', { name: 'Error texts' })
    expect(errors).not.toBeChecked()
    await user.click(errors)
    await user.click(screen.getByRole('checkbox', { name: 'Commerce data' }))
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(api.updatePolicy).toHaveBeenCalledWith(7, {
        ...POLICY,
        mcp_deny_classes: ['commerce', 'error_text'],
      }),
    )
  })

  it('offers Sign in when the session is a token', async () => {
    renderPane(<PoliciesPane />, '/', [
      [['me'], { ...ME, credential_type: 'personal_token', orgs: [{ ...ORG, permissions: [] }] }],
    ])
    expect(await screen.findByText('Security policies needs a browser sign-in')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Sign in' })).toBeInTheDocument()
  })
})

describe('Service accounts', () => {
  it('opens the inspector from a row and confirms delete inline in its footer', async () => {
    vi.mocked(api.deleteServiceAccount).mockResolvedValue()
    const sa: api.ServiceAccount = {
      id: 3,
      name: 'GitHub deploys',
      description: 'CI',
      kind: 'ci',
      role: 'viewer',
      disabled: false,
      visitor_data: false,
      created_at: '2026-11-01T00:00:00Z',
      expires_at: null,
      group: '',
      allowed_cidrs: null,
      unsupervised: false,
      write_without_confirmation: false,
    }
    renderPane(<ServiceAccountsPane />, '/', [
      [['org', 7, 'service-accounts'], { service_accounts: [sa] }],
      [['org', 7, 'service-accounts', 3, 'tokens'], { tokens: [] }],
    ])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /GitHub deploys/ }))
    const sheet = await screen.findByRole('dialog', { name: 'GitHub deploys' })
    await user.click(within(sheet).getByRole('button', { name: 'Delete…' }))
    expect(within(sheet).getByText(/Its tokens stop working immediately/)).toBeInTheDocument()
    expect(screen.queryByRole('alertdialog')).toBeNull()
    await user.click(within(sheet).getByRole('button', { name: 'Delete service account' }))
    expect(api.deleteServiceAccount).toHaveBeenCalledWith(7, 3)
  })

  it('confirms a token revoke as a step inside the sheet, with focus per §5.2', async () => {
    const sa: api.ServiceAccount = {
      id: 3,
      name: 'GitHub deploys',
      description: '',
      kind: 'ci',
      role: 'viewer',
      disabled: false,
      visitor_data: false,
      created_at: '2026-11-01T00:00:00Z',
      expires_at: null,
      group: '',
      allowed_cidrs: null,
      unsupervised: false,
      write_without_confirmation: false,
    }
    const token = (id: number, name: string): api.Token => ({
      id,
      org_id: 7,
      name,
      kind: 'service',
      legacy: false,
      service_account_id: 3,
      display: `adks_…000${id}`,
      scopes: ['stats:read'],
      site_ids: null,
      created_at: '2026-11-01T00:00:00Z',
      last_used_at: null,
      expires_at: null,
      restrictions: {},
    })
    const qc = renderPane(<ServiceAccountsPane />, '/', [
      [['org', 7, 'service-accounts'], { service_accounts: [sa] }],
      [
        ['org', 7, 'service-accounts', 3, 'tokens'],
        { tokens: [token(1, 'deploy'), token(2, 'nightly')] },
      ],
    ])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /GitHub deploys/ }))
    const sheet = await screen.findByRole('dialog', { name: 'GitHub deploys' })
    await user.click(within(sheet).getByRole('button', { name: 'Revoke deploy' }))
    // A step of the same sheet: no alert on top, Cancel focused.
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(screen.getByRole('dialog', { name: 'Revoke “deploy”?' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveFocus()
    // Esc goes back to the details and to the row's Revoke button.
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Revoke deploy' })).toHaveFocus())
    expect(screen.getByRole('dialog', { name: 'GitHub deploys' })).toBeInTheDocument()
    // Confirm: revoked, focus on the next token.
    await user.click(screen.getByRole('button', { name: 'Revoke deploy' }))
    vi.mocked(api.revokeServiceToken).mockImplementation(async () => {
      qc.setQueryData(['org', 7, 'service-accounts', 3, 'tokens'], {
        tokens: [token(2, 'nightly')],
      })
    })
    await user.click(screen.getByRole('button', { name: 'Revoke token' }))
    expect(api.revokeServiceToken).toHaveBeenCalledWith(7, 3, 1)
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Revoke nightly' })).toHaveFocus(),
    )
    expect(screen.queryByRole('button', { name: 'Revoke deploy' })).toBeNull()
  })
})

describe('Remove a member who supervises agents', () => {
  it('lists their agents and hands them to another member before removing', async () => {
    vi.mocked(api.updateServiceAccount).mockResolvedValue({} as api.ServiceAccount)
    vi.mocked(api.removeMember).mockResolvedValue({
      tokens_revoked: 0,
      invitations_revoked: 0,
      service_accounts: [],
      service_accounts_action: 'disabled',
      unsupervised_agents: [],
    })
    const digest: api.ServiceAccount = {
      id: 3,
      name: 'Digest',
      description: '',
      kind: 'agent',
      role: 'viewer',
      disabled: false,
      visitor_data: false,
      created_at: '2026-11-01T00:00:00Z',
      expires_at: null,
      group: '',
      allowed_cidrs: null,
      supervisor_user_id: 2,
      unsupervised: false,
      write_without_confirmation: false,
    }
    renderPane(<MembersPane />, '/', [
      [['org', 7, 'service-accounts'], { service_accounts: [digest] }],
    ])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Actions for Jonas Weber' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Remove…' }))
    const alert = await screen.findByRole('alertdialog')
    expect(within(alert).getByText('Digest')).toBeInTheDocument()
    await user.click(
      within(alert).getByRole('combobox', { name: '1 agent supervised by Jonas Weber' }),
    )
    await user.click(await screen.findByRole('option', { name: 'Hand them to Ana' }))
    await user.click(within(alert).getByRole('button', { name: 'Remove member' }))
    await waitFor(() => expect(api.removeMember).toHaveBeenCalledWith(7, 2, undefined))
    expect(api.updateServiceAccount).toHaveBeenCalledWith(7, 3, { supervisor_user_id: 1 })
    expect(vi.mocked(api.updateServiceAccount).mock.invocationCallOrder[0]).toBeLessThan(
      vi.mocked(api.removeMember).mock.invocationCallOrder[0] ?? 0,
    )
  })
})

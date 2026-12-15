import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as React from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { agentRestrictions, agentSnippets, ConnectAgentDialog, canSupervise } from './agent-wizard'
import { AiAccessPane } from './ai-access'
import * as api from './api'

vi.mock('./api', async (orig) => ({
  ...(await orig<typeof import('./api')>()),
  createEmbedProfile: vi.fn(),
  createServiceAccount: vi.fn(),
  createServiceToken: vi.fn(),
  revokeAllAIAccess: vi.fn(),
  revokeOrgOAuthGrant: vi.fn(),
  setServiceTokenRestrictions: vi.fn(),
  setWriteWithoutConfirmation: vi.fn(),
  updateEmbedProfile: vi.fn(),
  updateServiceAccount: vi.fn(),
}))

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
Element.prototype.scrollIntoView ??= () => {}
Element.prototype.hasPointerCapture ??= () => false
Element.prototype.releasePointerCapture ??= () => {}

const PERMS = ['org:read', 'members:read', 'service_accounts:manage', 'tokens:manage', 'audit:read']
const ORG = {
  id: 7,
  name: 'Acme',
  role: 'owner',
  visitor_data: false,
  sso_required: false,
  permissions: PERMS,
}
const ME = {
  credential_type: 'session',
  user: { id: 1, email: 'ana@acme.example', name: 'Ana' },
  orgs: [ORG],
}
const member = (user_id: number, name: string, role: string): api.Member => ({
  user_id,
  name,
  email: `${name.toLowerCase()}@acme.example`,
  email_verified: true,
  role,
  disabled: false,
  mfa: false,
  joined_at: '2026-11-01T00:00:00Z',
  last_login_at: null,
  site_grants: [],
  visitor_data: false,
})
const ROLES = [
  { id: 'owner', perms: ['org:read', 'stats:read', 'goals:write', 'visits:read'] },
  { id: 'analyst', perms: ['org:read', 'stats:read', 'goals:write'] },
  { id: 'viewer', perms: ['org:read', 'stats:read'] },
].map((r) => ({
  id: r.id,
  level: 'org',
  description: '',
  permissions: r.perms,
  visitor_data_adds: [],
}))
const POLICY: api.Policy = {
  mfa_required: false,
  session_idle_minutes: 60,
  session_max_hours: 24,
  token_max_days: 365,
  allow_non_expiring_tokens: true,
  mcp_enabled: true,
  mcp_scope_ceiling: ['stats:read'],
}
const agent = (over: Partial<api.ServiceAccount>): api.ServiceAccount => ({
  id: 3,
  name: 'Digest',
  description: '',
  kind: 'agent',
  role: 'viewer',
  disabled: false,
  visitor_data: false,
  created_at: '2026-12-01T00:00:00Z',
  expires_at: null,
  group: 'paperclip',
  supervisor_user_id: 1,
  allowed_cidrs: null,
  unsupervised: false,
  write_without_confirmation: false,
  ...over,
})
const token = (over: Partial<api.Token>): api.Token =>
  ({
    id: 11,
    name: 'Digest',
    kind: 'service',
    service_account_id: 3,
    scopes: ['stats:read'],
    site_ids: null,
    display: 'adks_…abcd',
    legacy: false,
    created_at: '2026-12-01T00:00:00Z',
    last_used_at: null,
    expires_at: null,
    ...over,
  }) as api.Token

function renderUI(ui: React.ReactNode, seed: [unknown[], unknown][] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], ME)
  qc.setQueryData(['sites'], {
    sites: [{ id: 4, org_id: 7, name: 'Shop', domain: 'shop.example', kind: 'website' }],
  })
  qc.setQueryData(['roles'], { roles: ROLES })
  qc.setQueryData(['org', 7, 'members'], {
    members: [member(1, 'Ana', 'owner'), member(2, 'Vic', 'viewer')],
  })
  qc.setQueryData(['org', 7, 'policies'], POLICY)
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
}

beforeEach(() => vi.clearAllMocks())

describe('agent helpers', () => {
  it('lets only members who hold the agent’s role supervise it', () => {
    const roles = ROLES as api.RoleInfo[]
    expect(canSupervise(roles, member(1, 'Ana', 'owner'), 'analyst', false)).toBe(true)
    expect(canSupervise(roles, member(2, 'Vic', 'viewer'), 'analyst', false)).toBe(false)
    expect(canSupervise(roles, member(2, 'Vic', 'viewer'), 'viewer', false)).toBe(true)
    expect(
      canSupervise(roles, { ...member(2, 'Vic', 'viewer'), disabled: true }, 'viewer', false),
    ).toBe(false)
  })

  it('turns the endpoint, classes and quota into token restrictions', () => {
    expect(agentRestrictions('readonly', { commerce: true, errorText: true }, '', '')).toEqual({
      write_mode: 'read',
    })
    expect(agentRestrictions('propose', { commerce: false, errorText: true }, '30', '0')).toEqual({
      write_mode: 'propose',
      deny_classes: ['commerce'],
      limits: { per_min: 30, per_day: undefined },
    })
  })

  it('builds client snippets that read the token from ADNEK_TOKEN', () => {
    const s = agentSnippets('https://a.example/mcp')
    expect(s.claude).toContain('claude mcp add --transport http adnek https://a.example/mcp')
    expect(s.claude).toContain('$ADNEK_TOKEN')
    expect(JSON.parse(s.http).mcpServers.adnek.headers.Authorization).toBe(`Bearer \${ADNEK_TOKEN}`)
    expect(JSON.parse(s.stdio).mcpServers.adnek.args).toContain('--stdio')
  })
})

describe('AI access', () => {
  it('lists apps and agents, marks never-expiring tokens and revokes all', async () => {
    vi.mocked(api.revokeAllAIAccess).mockResolvedValue({ grants_revoked: 1, tokens_revoked: 1 })
    renderUI(<AiAccessPane />, [
      [
        ['org', 7, 'oauth-grants'],
        {
          grants: [
            {
              id: 9,
              org_id: 7,
              org_name: 'Acme',
              client_id: 'https://claude.example/c.json',
              client_name: 'Claude',
              client_host: 'claude.example',
              registration: 'cimd',
              resource: 'https://a.example/mcp',
              scopes: ['stats:read'],
              site_ids: null,
              created_at: '2026-12-01T00:00:00Z',
              last_used_at: null,
              expires_at: '2027-01-01T00:00:00Z',
              user_id: 2,
              user_email: 'vic@acme.example',
              user_name: 'Vic',
            },
          ],
        },
      ],
      [
        ['org', 7, 'service-accounts'],
        {
          service_accounts: [
            agent({}),
            agent({
              id: 5,
              name: 'Orphan',
              group: '',
              supervisor_user_id: undefined,
              unsupervised: true,
            }),
            agent({ id: 6, name: 'CI', kind: 'ci' }),
          ],
        },
      ],
      [['org', 7, 'tokens'], { tokens: [token({})] }],
      [
        ['org', 7, 'audit', { days: 30, action: 'mcp.' }],
        { pages: [{ events: [] }], pageParams: [''] },
      ],
    ])
    expect(await screen.findByText('Claude')).toBeInTheDocument()
    expect(screen.getByText('Vic')).toBeInTheDocument()
    expect(screen.getByText('Digest')).toBeInTheDocument()
    expect(screen.queryByText('CI')).toBeNull() // not an agent
    expect(screen.getAllByText('Never expires').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Suspended – no supervisor').length).toBeGreaterThan(0)
    expect(screen.getByText('No activity in the last 30 days.')).toBeInTheDocument()

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Revoke all…' }))
    const alert = await screen.findByRole('alertdialog')
    await user.click(within(alert).getByRole('button', { name: 'Revoke all' }))
    await waitFor(() => expect(api.revokeAllAIAccess).toHaveBeenCalledWith(7))
  })
})

describe('AI access restrictions', () => {
  async function openEditor(tokens: api.Token[]) {
    renderUI(<AiAccessPane />, [
      [['org', 7, 'oauth-grants'], { grants: [] }],
      [['org', 7, 'service-accounts'], { service_accounts: [agent({})] }],
      [['org', 7, 'tokens'], { tokens }],
      [
        ['org', 7, 'audit', { days: 30, action: 'mcp.' }],
        { pages: [{ events: [] }], pageParams: [''] },
      ],
    ])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /^Actions for Digest/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Edit restrictions…' }))
    const dialog = await screen.findByRole('dialog', { name: 'MCP restrictions of Digest' })
    return { user, dialog }
  }

  it('replaces the MCP restrictions of every token of an agent when they agree', async () => {
    vi.mocked(api.setServiceTokenRestrictions).mockResolvedValue(token({}))
    const { user, dialog } = await openEditor([
      token({ restrictions: { toolsets: ['state', 'reporting'] } }),
      token({ id: 12, restrictions: { toolsets: ['reporting', 'state'], deny_classes: [] } }),
    ])
    expect(within(dialog).queryByRole('combobox', { name: 'Token' })).toBeNull()
    await user.click(within(dialog).getByRole('checkbox', { name: 'Commerce data' }))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(api.setServiceTokenRestrictions).toHaveBeenCalledTimes(2))
    for (const id of [11, 12])
      expect(api.setServiceTokenRestrictions).toHaveBeenCalledWith(7, 3, id, {
        toolsets: ['state', 'reporting'],
        deny_classes: ['commerce'],
      })
  })

  it('names the tokens a save missed and retries only those', async () => {
    vi.mocked(api.setServiceTokenRestrictions)
      .mockResolvedValueOnce(token({}))
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce(token({}))
    const { user, dialog } = await openEditor([
      token({}),
      token({ id: 12, name: 'Backup', display: 'adks_…wxyz' }),
    ])
    await user.click(within(dialog).getByRole('checkbox', { name: 'Commerce data' }))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(
      await within(dialog).findByText(/Not saved for Backup \(adks_…wxyz\)/),
    ).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(api.setServiceTokenRestrictions).toHaveBeenCalledTimes(3))
    expect(api.setServiceTokenRestrictions).toHaveBeenLastCalledWith(7, 3, 12, {
      deny_classes: ['commerce'],
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('edits tokens with different restrictions one at a time', async () => {
    vi.mocked(api.setServiceTokenRestrictions).mockResolvedValue(token({}))
    const { user, dialog } = await openEditor([
      token({ restrictions: { deny_classes: ['commerce'] } }),
      token({
        id: 12,
        name: 'Backup',
        display: 'adks_…wxyz',
        restrictions: { max_range_days: 30 },
      }),
    ])
    expect(within(dialog).getByText(/different restrictions/)).toBeInTheDocument()
    expect(within(dialog).getByRole('checkbox', { name: 'Commerce data' })).toBeChecked()
    await user.click(within(dialog).getByRole('combobox', { name: 'Token' }))
    await user.click(await screen.findByRole('option', { name: 'Backup (adks_…wxyz)' }))
    expect(within(dialog).getByRole('checkbox', { name: 'Commerce data' })).not.toBeChecked()
    await user.click(within(dialog).getByRole('checkbox', { name: 'Commerce data' }))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(api.setServiceTokenRestrictions).toHaveBeenCalledTimes(1))
    expect(api.setServiceTokenRestrictions).toHaveBeenCalledWith(7, 3, 12, {
      max_range_days: 30,
      deny_classes: ['commerce'],
    })
  })
})

describe('Skip confirmations', () => {
  const seed = (perms: string[], sa: api.ServiceAccount): [unknown[], unknown][] => [
    [['me'], { ...ME, orgs: [{ ...ORG, permissions: perms }] }],
    [['org', 7, 'oauth-grants'], { grants: [] }],
    [['org', 7, 'service-accounts'], { service_accounts: [sa] }],
    [['org', 7, 'tokens'], { tokens: [token({})] }],
    [
      ['org', 7, 'audit', { days: 30, action: 'mcp.' }],
      { pages: [{ events: [] }], pageParams: [''] },
    ],
  ]
  const menu = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(await screen.findByRole('button', { name: /^Actions for Digest/ }))
    return screen.findByRole('menu')
  }

  it('lets only owners turn it on, with a warning', async () => {
    vi.mocked(api.setWriteWithoutConfirmation).mockResolvedValue({ enabled: true })
    renderUI(<AiAccessPane />, seed([...PERMS, 'security:manage'], agent({})))
    const user = userEvent.setup()
    await user.click(
      within(await menu(user)).getByRole('menuitem', { name: 'Skip confirmations…' }),
    )
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Let Digest skip confirmations?',
    })
    expect(within(dialog).getByText(/A manipulated agent could then change/)).toBeTruthy()
    await user.click(within(dialog).getByRole('button', { name: 'Skip confirmations' }))
    await waitFor(() => expect(api.setWriteWithoutConfirmation).toHaveBeenCalledWith(7, 3, true))
  })

  it('shows it on the agent and turns it off', async () => {
    vi.mocked(api.setWriteWithoutConfirmation).mockResolvedValue({ enabled: false })
    renderUI(
      <AiAccessPane />,
      seed([...PERMS, 'security:manage'], agent({ write_without_confirmation: true })),
    )
    expect(await screen.findByText('Skips confirmations')).toBeTruthy()
    const user = userEvent.setup()
    await user.click(
      within(await menu(user)).getByRole('menuitem', { name: 'Require confirmations…' }),
    )
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Require confirmations for Digest?',
    })
    await user.click(within(dialog).getByRole('button', { name: 'Require confirmations' }))
    await waitFor(() => expect(api.setWriteWithoutConfirmation).toHaveBeenCalledWith(7, 3, false))
  })

  it('is not offered to admins', async () => {
    renderUI(<AiAccessPane />, seed(PERMS, agent({})))
    const user = userEvent.setup()
    expect(within(await menu(user)).queryByRole('menuitem', { name: /confirmations/ })).toBeNull()
  })
})

describe('Embed profiles', () => {
  const profile: api.EmbedProfile = {
    id: 21,
    org_id: 7,
    name: 'Portal',
    site_ids: [4],
    filter_dimension: 'visit_props.srv_customer',
    tools: ['query', 'get_timeseries', 'get_anomalies'],
    classes: ['aggregate', 'commerce'],
    ttl_minutes: 15,
    quota_per_min: 20,
    enabled: true,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    last_used_at: null,
  }
  const seed = (profiles: api.EmbedProfile[]): [unknown[], unknown][] => [
    [['me'], { ...ME, orgs: [{ ...ORG, permissions: [...PERMS, 'ai:configure'] }] }],
    [['org', 7, 'oauth-grants'], { grants: [] }],
    [['org', 7, 'service-accounts'], { service_accounts: [] }],
    [['org', 7, 'tokens'], { tokens: [] }],
    [['org', 7, 'embed-profiles'], { profiles }],
    [
      ['org', 7, 'audit', { days: 30, action: 'mcp.' }],
      { pages: [{ events: [] }], pageParams: [''] },
    ],
  ]

  it('lists the profiles with their filter dimension, access and last use', async () => {
    const used = new Date(Date.now() - 5 * 60_000).toISOString()
    renderUI(
      <AiAccessPane />,
      seed([profile, { ...profile, id: 22, name: 'Old', enabled: false, last_used_at: used }]),
    )
    expect(await screen.findByText('Portal')).toBeInTheDocument()
    expect(screen.getByText('Never')).toBeInTheDocument()
    expect(document.querySelector(`time[datetime="${used}"]`)).not.toBeNull()
    expect(screen.getAllByText('visit_props.srv_customer')).toHaveLength(2)
    expect(screen.getAllByText('Shop')).toHaveLength(2) // site names (list rows in jsdom)
    expect(screen.getByText('Disabled')).toBeInTheDocument()
  })

  it('creates a profile from the property choice and key', async () => {
    vi.mocked(api.createEmbedProfile).mockResolvedValue(profile)
    renderUI(<AiAccessPane />, seed([]))
    expect(await screen.findByText('No embed profiles yet')).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'New embed profile' }))
    const dialog = await screen.findByRole('dialog', { name: 'New embed profile' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'Portal')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Shop' }))
    await user.type(within(dialog).getByRole('textbox', { name: 'Property key' }), 'customer id')
    await user.click(within(dialog).getByRole('button', { name: 'Create profile' }))
    expect(
      within(dialog).getByText('Use only letters, digits, “_”, “.” and “-”.'),
    ).toBeInTheDocument()
    expect(api.createEmbedProfile).not.toHaveBeenCalled()
    await user.clear(within(dialog).getByRole('textbox', { name: 'Property key' }))
    await user.type(within(dialog).getByRole('textbox', { name: 'Property key' }), 'customer_id')
    await user.click(within(dialog).getByRole('radio', { name: 'Per visit' }))
    await user.click(within(dialog).getByRole('checkbox', { name: 'Unusual days' }))
    await user.click(within(dialog).getByRole('checkbox', { name: 'Commerce data' }))
    await user.click(within(dialog).getByRole('button', { name: 'Create profile' }))
    await waitFor(() =>
      expect(api.createEmbedProfile).toHaveBeenCalledWith(7, {
        name: 'Portal',
        site_ids: [4],
        filter_dimension: 'visit_props.srv_customer_id',
        tools: ['query', 'get_timeseries', 'render_chart'],
        classes: ['aggregate', 'commerce'],
        ttl_minutes: 15,
        quota_per_min: 20,
      }),
    )
  })

  it('warns after saving when the srv_ key has data from before the trusted rule', async () => {
    vi.mocked(api.createEmbedProfile).mockResolvedValue({ ...profile, legacy_data: 'found' })
    renderUI(<AiAccessPane />, seed([]))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'New embed profile' }))
    const dialog = await screen.findByRole('dialog', { name: 'New embed profile' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'Portal')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Shop' }))
    await user.type(within(dialog).getByRole('textbox', { name: 'Property key' }), 'customer')
    await user.click(within(dialog).getByRole('button', { name: 'Create profile' }))
    const saved = await screen.findByRole('dialog', { name: 'Profile saved' })
    expect(within(saved).getByText(/carry srv_customer from before/)).toBeInTheDocument()
    await user.click(within(saved).getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('warns after saving when the srv_ check could not run', async () => {
    vi.mocked(api.createEmbedProfile).mockResolvedValue({ ...profile, legacy_data: 'unknown' })
    renderUI(<AiAccessPane />, seed([]))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'New embed profile' }))
    const dialog = await screen.findByRole('dialog', { name: 'New embed profile' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'Portal')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Shop' }))
    await user.type(within(dialog).getByRole('textbox', { name: 'Property key' }), 'customer')
    await user.click(within(dialog).getByRole('button', { name: 'Create profile' }))
    const saved = await screen.findByRole('dialog', { name: 'Profile saved' })
    expect(within(saved).getByText(/couldn’t check whether events/)).toBeInTheDocument()
  })

  it('disables a profile with exactly {enabled: false}', async () => {
    vi.mocked(api.updateEmbedProfile).mockResolvedValue({ ...profile, enabled: false })
    renderUI(<AiAccessPane />, seed([profile]))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /^Actions for Portal/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Disable…' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Disable Portal?' })
    await user.click(within(dialog).getByRole('button', { name: 'Disable' }))
    await waitFor(() =>
      expect(api.updateEmbedProfile).toHaveBeenCalledWith(7, 21, { enabled: false }),
    )
  })
})

describe('Connect an agent', () => {
  it('creates the agent and its read-only token, then shows the token once with snippets', async () => {
    vi.mocked(api.createServiceAccount).mockResolvedValue(agent({ name: 'Digest' }))
    vi.mocked(api.createServiceToken).mockResolvedValue({
      ...token({ expires_at: '2027-03-14T00:00:00Z' }),
      token: 'adks_secret',
    } as api.CreatedToken)
    renderUI(<ConnectAgentDialog org={ORG} onClose={() => {}} />)
    const user = userEvent.setup()
    await user.type(await screen.findByRole('textbox', { name: 'Name' }), 'Digest')
    await user.type(screen.getByRole('textbox', { name: /Group/ }), 'paperclip')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    // Selected sites by default: one must be ticked.
    await user.click(await screen.findByRole('button', { name: 'Connect agent' }))
    expect(await screen.findByText('Choose at least one website or app.')).toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: 'Shop' }))
    expect(screen.getByRole('checkbox', { name: 'Visitor-level data' })).toBeDisabled() // ceiling
    await user.click(screen.getByRole('button', { name: 'Connect agent' }))
    await waitFor(() =>
      expect(api.createServiceAccount).toHaveBeenCalledWith(7, {
        name: 'Digest',
        kind: 'agent',
        role: 'viewer',
        visitor_data: undefined,
        group: 'paperclip',
        supervisor_user_id: 1,
        allowed_cidrs: undefined,
      }),
    )
    expect(api.createServiceToken).toHaveBeenCalledWith(7, 3, {
      name: 'Digest',
      scopes: ['stats:read'],
      site_ids: [4],
      restrictions: { write_mode: 'read' },
      expires_in_days: 90,
    })
    expect(await screen.findByText('adks_secret')).toBeInTheDocument()
    expect(screen.getByText('Agent connected')).toBeInTheDocument()
    expect(screen.getByDisplayValue(/\/mcp\/readonly$/)).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Claude Code' })).toBeInTheDocument()
    expect(document.body.textContent).toContain('claude mcp add')
  })

  it('offers “never expires” to owners and admins whatever the org policy (§12.8)', async () => {
    for (const [role, offered] of [
      ['owner', true],
      ['analyst', false],
    ] as const) {
      vi.mocked(api.createServiceAccount).mockResolvedValue(agent({ name: 'Digest' }))
      vi.mocked(api.createServiceToken).mockResolvedValue({
        ...token({}),
        token: 'adks_secret',
      } as api.CreatedToken)
      renderUI(<ConnectAgentDialog org={{ ...ORG, role }} onClose={() => {}} />, [
        [['org', 7, 'policies'], { ...POLICY, allow_non_expiring_tokens: false }],
      ])
      const user = userEvent.setup()
      await user.type(await screen.findByRole('textbox', { name: 'Name' }), 'Digest')
      await user.click(screen.getByRole('button', { name: 'Continue' }))
      await user.click(await screen.findByRole('combobox', { name: /Lifetime/ }))
      const never = screen.queryByRole('option', { name: 'Never expires' })
      expect(!!never).toBe(offered)
      if (never) {
        await user.click(never)
        await user.click(screen.getByRole('checkbox', { name: 'Shop' }))
        await user.click(screen.getByRole('button', { name: 'Connect agent' }))
        await waitFor(() =>
          expect(api.createServiceToken).toHaveBeenCalledWith(
            7,
            3,
            expect.objectContaining({ never_expires: true }),
          ),
        )
      }
      cleanup()
    }
  })

  it('creates an OAuth client with public keys instead of a token, without a secret to show', async () => {
    vi.mocked(api.createServiceAccount).mockResolvedValue(agent({ name: 'Hermes' }))
    vi.mocked(api.createServiceToken).mockResolvedValue({
      ...token({}),
      token: '',
      client_id: 'adkc_HERMES',
      oauth_client_id: 'adkc_HERMES',
      client_auth: 'private_key_jwt',
    } as api.CreatedToken)
    renderUI(<ConnectAgentDialog org={ORG} onClose={() => {}} />)
    const user = userEvent.setup()
    await user.type(await screen.findByRole('textbox', { name: 'Name' }), 'Hermes')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(await screen.findByRole('checkbox', { name: 'Shop' }))
    await user.click(screen.getByRole('combobox', { name: /Sign-in/ }))
    await user.click(await screen.findByRole('option', { name: 'OAuth client with a public key' }))
    const keys = screen.getByRole('textbox', { name: /Public keys/ })
    await user.click(screen.getByRole('button', { name: 'Connect agent' }))
    expect(await screen.findByText(/Paste a JWK Set/)).toBeInTheDocument()
    expect(api.createServiceToken).not.toHaveBeenCalled()
    const jwks = { keys: [{ kty: 'EC', crv: 'P-256', x: 'x', y: 'y' }] }
    await user.click(keys)
    await user.paste(JSON.stringify(jwks))
    await user.click(screen.getByRole('button', { name: 'Connect agent' }))
    await waitFor(() =>
      expect(api.createServiceToken).toHaveBeenCalledWith(
        7,
        3,
        expect.objectContaining({ oauth_client: { jwks } }),
      ),
    )
    expect(await screen.findByDisplayValue('adkc_HERMES')).toBeInTheDocument()
    expect(screen.getByDisplayValue(/\/oauth\/token$/)).toBeInTheDocument()
    expect(screen.getByText(/there is no secret to copy/)).toBeInTheDocument()
  })
})

describe('Edit an agent', () => {
  it('assigns a supervisor to a suspended agent and edits its group and networks', async () => {
    vi.mocked(api.updateServiceAccount).mockResolvedValue(agent({}))
    renderUI(<AiAccessPane />, [
      [['org', 7, 'oauth-grants'], { grants: [] }],
      [
        ['org', 7, 'service-accounts'],
        {
          service_accounts: [
            agent({ id: 5, name: 'Orphan', supervisor_user_id: 9, unsupervised: true }),
          ],
        },
      ],
      [['org', 7, 'tokens'], { tokens: [] }],
      [
        ['org', 7, 'audit', { days: 30, action: 'mcp.' }],
        { pages: [{ events: [] }], pageParams: [''] },
      ],
    ])
    expect(await screen.findByText('Suspended – no supervisor')).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Actions for Orphan/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Assign a supervisor…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Assign a supervisor to Orphan' })
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(
      within(dialog).getByText('Choose a member who holds at least the agent’s role.'),
    ).toBeInTheDocument()
    expect(api.updateServiceAccount).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole('combobox', { name: /Supervisor/ }))
    await user.click(await screen.findByRole('option', { name: 'Vic (vic@acme.example)' }))
    await user.type(within(dialog).getByRole('textbox', { name: /Allowed networks/ }), '10.0.0.0/8')
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.updateServiceAccount).toHaveBeenCalledWith(7, 5, {
        group: 'paperclip',
        supervisor_user_id: 2,
        allowed_cidrs: ['10.0.0.0/8'],
      }),
    )
  })
})

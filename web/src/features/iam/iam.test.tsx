import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as React from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Stepper } from '@/components/ui/stepper'
import { TooltipProvider } from '@/components/ui/tooltip'
import { ApiError } from '@/lib/api/client'
import * as api from './api'
import { ConsentForm } from './consent'
import { SecondFactorStep } from './login'
import { AppsPane } from './my-apps'
import { TokensPane } from './my-tokens'
import { ProfilePane } from './profile'
import { encodeQr } from './qr'
import { registerReauth, withReauth } from './reauth'
import { RolePicker } from './role-picker'
import { passwordHint, recentSessions, SecurityPane } from './security'
import { passwordError } from './setup-wizard'
import { CreateTokenDialog } from './tokens'
import { b64uToBytes, bytesToB64u } from './webauthn'

vi.mock('./api', async (orig) => ({
  ...(await orig<typeof import('./api')>()),
  loginSecondFactor: vi.fn(),
  loginWithPasskey: vi.fn(),
  decideConsent: vi.fn(),
  revokeMyOAuthGrant: vi.fn(),
  beginTotp: vi.fn(),
  confirmTotp: vi.fn(),
  regenerateRecoveryCodes: vi.fn(),
  reauthWithPassword: vi.fn(),
  renamePasskey: vi.fn(),
}))

const SITES = [
  { id: 1, org_id: 7, name: 'Shop', domain: 'shop.example.com' },
  { id: 2, org_id: 7, name: 'Blog', domain: 'blog.example.com' },
  { id: 3, org_id: 9, name: 'Other', domain: 'other.example.com' },
]

function wrap(ui: React.ReactNode, seed: [unknown[], unknown][] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['sites'], { sites: SITES })
  for (const [k, v] of seed) qc.setQueryData(k, v)
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>{ui}</TooltipProvider>
    </QueryClientProvider>,
  )
}

/** Settings panes read ?action= and link to other panes: render them inside a router. */
function wrapRouted(ui: React.ReactNode, seed: [unknown[], unknown][] = []) {
  const root = createRootRoute({ component: () => ui })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return wrap(<RouterProvider router={router} />, seed)
}

const USER = {
  id: 1,
  name: 'Ana',
  email: 'a@b.co',
  email_verified: true,
  has_password: true,
  totp: false,
  passkeys: false,
  aal: 1,
  auth_method: 'password',
  instance_admin: false,
  locale: 'en',
}
const ME = {
  credential_type: 'session',
  user: USER,
  orgs: [{ id: 7, name: 'Acme', role: 'owner', permissions: ['stats:read'], visitor_data: true }],
}

const ROLES: api.RoleInfo[] = [
  {
    id: 'owner',
    level: 'org',
    description: 'Everything.',
    permissions: ['org:read', 'org:delete', 'members:manage'],
    visitor_data_adds: [],
  },
  {
    id: 'admin',
    level: 'org',
    description: 'Manages members.',
    permissions: ['org:read', 'members:manage'],
    visitor_data_adds: [],
  },
  {
    id: 'viewer',
    level: 'org',
    description: 'Sees reports.',
    permissions: ['org:read', 'stats:read'],
    visitor_data_adds: ['visits:read'],
  },
]

// Radix measures with ResizeObserver, which jsdom lacks.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

beforeEach(() => vi.clearAllMocks())

describe('RolePicker', () => {
  it('shows plain-language descriptions and blocks roles above the actor', async () => {
    const onChange = vi.fn()
    render(
      <RolePicker
        roles={ROLES}
        options={['owner', 'admin', 'viewer']}
        value="viewer"
        onChange={onChange}
        actorPerms={['org:read', 'members:manage', 'stats:read']}
      />,
    )
    const owner = screen.getByRole('radio', { name: /Owner/ })
    expect(owner).toBeDisabled()
    expect(owner).toHaveAccessibleDescription(/Only owners can make someone an owner/)
    expect(screen.getByRole('radio', { name: /Viewer/ })).toBeChecked()
    expect(screen.getByRole('radio', { name: /Viewer/ })).toHaveAccessibleDescription(
      /Sees all reports/,
    )
    await userEvent.click(screen.getByRole('radio', { name: /Admin/ }))
    expect(onChange).toHaveBeenCalledWith('admin')
    // "What can a Viewer do?" lists the add-on separately.
    await userEvent.click(screen.getByText(/What can a Viewer do/))
    expect(screen.getByText(/\(with visitor data\)/)).toBeInTheDocument()
  })

  it('explains locked roles (last owner)', () => {
    render(
      <RolePicker
        roles={ROLES}
        options={['owner', 'admin']}
        value="owner"
        onChange={() => {}}
        actorPerms={['org:read', 'org:delete', 'members:manage']}
        locked={{ admin: 'Ana is the only owner. Make someone else an owner first.' }}
      />,
    )
    expect(screen.getByRole('radio', { name: /Admin/ })).toBeDisabled()
    expect(screen.getByRole('radio', { name: /Admin/ })).toHaveAccessibleDescription(/only owner/)
  })
})

describe('Token show-once', () => {
  it('creates a token, shows the secret once and asks before closing without a copy', async () => {
    const create = vi.fn().mockResolvedValue({
      id: 5,
      name: 'CI deploys',
      token: 'adks_secret123',
    } as unknown as api.CreatedToken)
    const onOpenChange = vi.fn()
    wrap(
      <CreateTokenDialog
        open
        onOpenChange={onOpenChange}
        title="New token"
        orgs={[{ id: 7, name: 'Acme', perms: ['stats:read', 'org:read'] }]}
        create={create}
      />,
    )
    const user = userEvent.setup()
    // Only scopes the owner holds are offered.
    expect(screen.queryByRole('checkbox', { name: /Edit configuration/ })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    expect(screen.getByText(/Name the token/)).toBeInTheDocument()
    expect(create).not.toHaveBeenCalled()

    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'CI deploys')
    await user.click(screen.getByRole('radio', { name: 'Selected websites and apps' }))
    await user.click(screen.getByRole('checkbox', { name: /Shop/ }))
    expect(screen.queryByRole('checkbox', { name: /Other/ })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    expect(create).toHaveBeenCalledWith(7, {
      name: 'CI deploys',
      scopes: ['stats:read'],
      site_ids: [1],
      expires_in_days: 90,
    })

    expect(await screen.findByText('adks_secret123')).toBeInTheDocument()
    // Esc before any copy asks inline instead of closing (settings.md §5.5).
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
    expect(screen.getByText(/Close without copying/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('sends MCP restrictions only when some are set', async () => {
    const create = vi.fn().mockResolvedValue({
      token: 'adks_x',
      name: 'agent',
      scopes: [],
    } as unknown as api.CreatedToken)
    wrap(
      <CreateTokenDialog
        open
        onOpenChange={() => {}}
        title="New token"
        orgs={[{ id: 7, name: 'Acme', perms: ['stats:read'] }]}
        create={create}
      />,
    )
    const user = userEvent.setup()
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'agent')
    await user.click(screen.getByText('MCP restrictions'))
    await user.click(screen.getByRole('checkbox', { name: 'Commerce data' }))
    await user.click(screen.getByRole('checkbox', { name: 'Insights' }))
    await user.type(screen.getByRole('spinbutton', { name: 'Calls per minute' }), '30')
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    expect(create).toHaveBeenCalledWith(
      7,
      expect.objectContaining({
        restrictions: {
          deny_classes: ['commerce'],
          toolsets: ['insights'],
          limits: { per_min: 30 },
        },
      }),
    )
  })
})

describe('Login second factor', () => {
  const attempt: api.LoginResult = {
    status: 'second_factor_required',
    attempt_token: 'att',
    methods: ['totp', 'recovery_code'],
  }

  it('verifies an authenticator code', async () => {
    vi.mocked(api.loginSecondFactor).mockResolvedValue({ status: 'authenticated' })
    const onDone = vi.fn()
    render(<SecondFactorStep attempt={attempt} onDone={onDone} onRestart={() => {}} />)
    const input = screen.getByRole('textbox', { name: 'Authenticator code' })
    expect(input).toHaveFocus()
    await userEvent.type(input, '123 456')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(api.loginSecondFactor).toHaveBeenCalledWith('att', 'totp', '123 456')
    await waitFor(() => expect(onDone).toHaveBeenCalled())
  })

  it('says only that the code failed, links the error, and handles rate limits', async () => {
    vi.mocked(api.loginSecondFactor)
      .mockRejectedValueOnce(
        new ApiError(401, 'invalid email, password or code', 'invalid_credentials'),
      )
      .mockRejectedValueOnce(new ApiError(429, 'too many', 'rate_limited', 180))
    render(<SecondFactorStep attempt={attempt} onDone={() => {}} onRestart={() => {}} />)
    const input = screen.getByRole('textbox', { name: 'Authenticator code' })
    await userEvent.type(input, '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('That code didn’t work')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input.getAttribute('aria-describedby')).toContain(alert.id)
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Try again in 3 minutes.')
  })

  it('switches to a recovery code and restarts an expired attempt', async () => {
    vi.mocked(api.loginSecondFactor).mockRejectedValue(new ApiError(401, 'expired', 'unauthorized'))
    const onRestart = vi.fn()
    render(<SecondFactorStep attempt={attempt} onDone={() => {}} onRestart={onRestart} />)
    await userEvent.click(screen.getByRole('button', { name: 'Use a recovery code instead' }))
    await userEvent.type(screen.getByRole('textbox', { name: 'Recovery code' }), 'ABCDE-FGHIJ')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(api.loginSecondFactor).toHaveBeenCalledWith('att', 'recovery_code', 'ABCDE-FGHIJ')
    await waitFor(() => expect(onRestart).toHaveBeenCalledWith(expect.stringMatching(/5 minutes/)))
  })
})

describe('OAuth consent', () => {
  const details: api.ConsentDetails = {
    client: {
      client_id: 'https://claude.ai/oauth/client.json',
      name: 'Claude',
      registration: 'cimd',
      verified_host: 'claude.ai',
      redirect_host: 'claude.ai',
      localhost_only: false,
    },
    resource: 'https://adnek.example/mcp',
    scopes: [
      { scope: 'stats:read', default: true },
      { scope: 'config:write', default: false },
    ],
    orgs: [
      { id: 7, name: 'Acme', available: true, scopes: ['stats:read', 'config:write'] },
      { id: 9, name: 'Beta', available: false, reason: 'mcp_disabled', scopes: [] },
    ],
    durations_days: [1, 30, 90],
    default_duration_days: 30,
  }

  it('shows client and redirect host, read-only defaults and disabled orgs with a reason', async () => {
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, assign })
    vi.mocked(api.decideConsent).mockResolvedValue({ redirect_to: 'https://claude.ai/cb?code=x' })
    wrap(<ConsentForm query="client_id=x&state=s" d={details} />)
    expect(screen.getByRole('heading', { level: 1, name: 'Connect Claude' })).toBeInTheDocument()
    expect(screen.getByText('claude.ai', { selector: 'strong' })).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: /Read aggregated analytics/ })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: /Edit configuration/ })).not.toBeChecked()
    const beta = screen.getByRole('radio', { name: /Beta/ })
    expect(beta).toBeDisabled()
    expect(beta).toHaveAccessibleDescription(/turned off connections/)
    expect(screen.getByRole('radio', { name: '30 days' })).toBeChecked()

    await userEvent.click(screen.getByRole('radio', { name: '90 days' }))
    await userEvent.click(screen.getByRole('button', { name: 'Allow access' }))
    expect(api.decideConsent).toHaveBeenCalledWith({
      request: 'client_id=x&state=s',
      approve: true,
      org_id: 7,
      scopes: ['stats:read'],
      site_ids: null,
      duration_days: 90,
    })
    await waitFor(() => expect(assign).toHaveBeenCalledWith('https://claude.ai/cb?code=x'))
    vi.unstubAllGlobals()
  })

  it('says when two-step verification or single sign-on stands in the way', () => {
    wrap(
      <ConsentForm
        query="q"
        d={{
          ...details,
          orgs: [
            ...details.orgs,
            { id: 11, name: 'Gamma', available: false, reason: 'mfa_required', scopes: [] },
            { id: 12, name: 'Delta', available: false, reason: 'sso_required', scopes: [] },
          ],
        }}
      />,
    )
    expect(screen.getByRole('radio', { name: /Gamma/ })).toHaveAccessibleDescription(
      /requires two-step verification/,
    )
    expect(screen.getByRole('radio', { name: /Delta/ })).toHaveAccessibleDescription(
      /requires single sign-on/,
    )
  })

  it('narrows an MCP connection to the chosen toolsets', async () => {
    vi.stubGlobal('location', { ...window.location, assign: vi.fn() })
    vi.mocked(api.decideConsent).mockResolvedValue({ redirect_to: 'https://claude.ai/cb?code=x' })
    wrap(<ConsentForm query="q" d={details} />)
    await userEvent.click(screen.getByRole('checkbox', { name: 'Insights' }))
    await userEvent.click(screen.getByRole('checkbox', { name: 'Reports' }))
    await userEvent.click(screen.getByRole('button', { name: 'Allow access' }))
    expect(api.decideConsent).toHaveBeenCalledWith(
      expect.objectContaining({ toolsets: ['insights', 'reporting'] }),
    )
    vi.unstubAllGlobals()
  })

  it('denies', async () => {
    vi.stubGlobal('location', { ...window.location, assign: vi.fn() })
    vi.mocked(api.decideConsent).mockResolvedValue({
      redirect_to: 'https://claude.ai/cb?error=access_denied',
    })
    wrap(
      <ConsentForm
        query="q=1"
        d={{
          ...details,
          client: { ...details.client, localhost_only: true, verified_host: undefined },
        }}
      />,
    )
    expect(screen.getByText(/Only approve if you started this connection/)).toBeInTheDocument()
    expect(screen.getByText(/Unverified/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Deny' }))
    expect(vi.mocked(api.decideConsent).mock.calls[0]?.[0]).toMatchObject({
      approve: false,
      scopes: [],
    })
    vi.unstubAllGlobals()
  })
})

describe('Setup wizard pieces', () => {
  it('Stepper marks done and current steps without relying on color', () => {
    render(<Stepper steps={['Setup token', 'Your account', 'Organization']} current={1} />)
    const items = within(screen.getByRole('list')).getAllByRole('listitem')
    expect(items[0]).toHaveTextContent('Setup token (done)')
    expect(items[1]).toHaveAttribute('aria-current', 'step')
    expect(items[2]).not.toHaveAttribute('aria-current')
  })

  it('validates passwords like the API (15–256 characters)', () => {
    expect(passwordError('short', 'short')).toMatch(/15/)
    expect(passwordError('a long enough passphrase', 'a long enough passphrase')).toBeUndefined()
    expect(passwordError('a long enough passphrase', 'different')).toMatch(/match/)
  })
})

describe('Connected apps', () => {
  it('lists OAuth grants and disconnects from the row menu after confirmation', async () => {
    vi.mocked(api.revokeMyOAuthGrant).mockResolvedValue()
    const grant = {
      id: 4,
      org_id: 7,
      org_name: 'Acme',
      client_id: 'https://claude.ai/c.json',
      client_name: 'Claude',
      client_host: 'claude.ai',
      registration: 'cimd',
      resource: 'https://x/mcp',
      scopes: ['stats:read'],
      site_ids: null,
      created_at: '2026-12-01T10:00:00Z',
      last_used_at: null,
      expires_at: '2099-03-01T10:00:00Z',
    }
    wrapRouted(<AppsPane />, [
      [['me'], ME],
      [['me', 'oauth-grants'], { grants: [grant] }],
    ])
    expect(await screen.findByText('Claude')).toBeInTheDocument()
    expect(screen.getByText(/claude\.ai/)).toBeInTheDocument()
    expect(screen.getByText(/MCP · Read/)).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Actions for Claude' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Disconnect…' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Disconnect Claude?' })
    expect(dialog).toHaveTextContent('It will need your approval again')
    await user.click(within(dialog).getByRole('button', { name: 'Disconnect' }))
    expect(api.revokeMyOAuthGrant).toHaveBeenCalledWith(4)
  })

  it('shows the empty state', async () => {
    wrapRouted(<AppsPane />, [
      [['me'], ME],
      [['me', 'oauth-grants'], { grants: [] }],
    ])
    expect(await screen.findByText('No connected apps')).toBeInTheDocument()
  })
})

describe('API tokens', () => {
  it('shows scopes as chips, expiry warnings and the empty state action', async () => {
    const soon = new Date(Date.now() + 6 * 86_400_000 - 60_000).toISOString()
    const token = (id: number, name: string, expires_at: string | null, scopes: string[]) => ({
      id,
      name,
      display: `adk_…${id}f3a`,
      kind: 'personal',
      legacy: false,
      org_id: 7,
      scopes,
      site_ids: id === 1 ? null : [2],
      created_at: '2026-12-01T10:00:00Z',
      last_used_at: null,
      expires_at,
    })
    wrapRouted(<TokensPane />, [
      [['me'], ME],
      [
        ['me', 'tokens'],
        {
          tokens: [
            token(1, 'Laptop CLI', soon, ['stats:read', 'visits:read', 'goals:write']),
            token(2, 'Grafana', null, ['stats:read']),
          ],
        },
      ],
    ])
    expect(await screen.findByText('Laptop CLI')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'API tokens' })).toBeInTheDocument()
    expect(screen.getByText(/Tokens act as you/)).toBeInTheDocument()
    expect(screen.getByText(/Expires in/).parentElement).toHaveTextContent('6 days')
    expect(screen.getByText('Never')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Actions for Grafana' })).toBeInTheDocument()
  })

  it('offers Create token once, in the head row (v3 D8)', async () => {
    wrapRouted(<TokensPane />, [
      [['me'], ME],
      [['me', 'tokens'], { tokens: [] }],
    ])
    expect(await screen.findAllByText('No tokens yet')).not.toHaveLength(0)
    expect(screen.getAllByRole('button', { name: 'Create token' })).toHaveLength(1)
  })
})

describe('Sign-in & security', () => {
  const seed: [unknown[], unknown][] = [
    [['me'], ME],
    [['setup-status'], { passkeys: false, totp: true, email: false }],
    [['me', 'passkeys'], { passkeys: [] }],
    [
      ['me', 'sessions'],
      {
        sessions: [
          {
            id: 1,
            aal: 1,
            auth_method: 'password',
            created_at: '2026-12-01T10:00:00Z',
            current: true,
            device: 'Firefox on Windows',
            expires_at: '2027-01-01T10:00:00Z',
            ip_prefix: '192.0.2.0/24',
            last_seen_at: '2026-12-01T10:00:00Z',
          },
        ],
      },
    ],
  ]

  it('renames a passkey inline: Enter saves, Esc cancels and returns focus', async () => {
    vi.mocked(api.renamePasskey).mockResolvedValue({} as never)
    const key = {
      id: 4,
      name: 'MacBook',
      synced: true,
      created_at: '2026-11-01T00:00:00Z',
      last_used_at: null,
    }
    wrapRouted(<SecurityPane />, [...seed, [['me', 'passkeys'], { passkeys: [key] }]])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Rename MacBook' }))
    const input = screen.getByRole('textbox', { name: 'Passkey name' })
    expect(input).toHaveFocus()
    await user.keyboard('Work laptop{Escape}')
    expect(api.renamePasskey).not.toHaveBeenCalled()
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Rename MacBook' })).toHaveFocus(),
    )
    // The ⋯ menu offers Rename too.
    await user.click(screen.getByRole('button', { name: 'Actions for MacBook' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Rename' }))
    await user.clear(await screen.findByRole('textbox', { name: 'Passkey name' }))
    await user.keyboard('  Work laptop {Enter}')
    await waitFor(() => expect(api.renamePasskey).toHaveBeenCalledWith(4, 'Work laptop'))
  })

  it('shows this session + the 4 most recent others; Show all reveals the rest in place', async () => {
    const session = (id: number, minutesAgo: number, current = false) => ({
      id,
      aal: 1,
      auth_method: 'password',
      created_at: '2026-12-01T10:00:00Z',
      current,
      device: `Browser ${id}`,
      idp_mfa: '',
      expires_at: '2027-01-01T10:00:00Z',
      ip_prefix: '192.0.2.0/24',
      last_seen_at: new Date(
        Date.parse('2026-12-10T12:00:00Z') - minutesAgo * 60_000,
      ).toISOString(),
    })
    // The current session is not the most recent one here: it is kept anyway.
    const list = [session(1, 90, true), ...[5, 1, 30, 2, 60, 3].map((m, i) => session(i + 2, m))]
    expect(recentSessions(list).map((s) => s.id)).toEqual([1, 3, 5, 7, 2])

    wrapRouted(<SecurityPane />, [...seed, [['me', 'sessions'], { sessions: list }]])
    const user = userEvent.setup()
    const rows = () =>
      screen.getAllByText(/^Browser \d+$/).map((e) => e.textContent?.replace('Browser ', ''))
    await screen.findByText('Browser 1')
    expect(rows()).toHaveLength(5)
    expect(rows()).not.toContain('6')
    // "Sign out other sessions…" stays.
    expect(screen.getByRole('button', { name: 'Sign out other sessions…' })).toBeInTheDocument()

    const more = screen.getByRole('button', { name: 'Show all 7 sessions' })
    expect(more).toHaveAttribute('aria-expanded', 'false')
    more.focus()
    await user.keyboard('{Enter}')
    expect(rows()).toHaveLength(7)
    const fewer = screen.getByRole('button', { name: 'Show fewer' })
    expect(fewer).toBe(more)
    expect(fewer).toHaveFocus()
    expect(fewer).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('Showing all 7 sessions')).toHaveAttribute('aria-live', 'polite')

    // Collapsing pulls the button up: it is scrolled back into view (jsdom has no scrollIntoView).
    const scroll = vi.fn()
    Element.prototype.scrollIntoView = scroll
    await user.keyboard(' ')
    await waitFor(() => expect(scroll).toHaveBeenCalledWith({ block: 'nearest' }))
    expect(rows()).toHaveLength(5)
    expect(screen.getByRole('button', { name: 'Show all 7 sessions' })).toHaveFocus()
    expect(screen.getByText('Showing 5 of 7 sessions')).toBeInTheDocument()
  })

  it('has no Show all button with 5 sessions or fewer', async () => {
    wrapRouted(<SecurityPane />, seed)
    expect(await screen.findByText('Firefox on Windows')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Show all/ })).toBeNull()
  })

  it('shows how many recovery codes are left', async () => {
    wrapRouted(<SecurityPane />, [
      ...seed,
      [['me'], { ...ME, user: { ...USER, totp: true, recovery_codes_left: 3 } }],
    ])
    expect(await screen.findByText('3 codes left')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Regenerate…' })).toBeInTheDocument()
  })

  it('sets up TOTP in three steps: scan, code verified on the 6th digit, saved codes', async () => {
    vi.mocked(api.beginTotp).mockResolvedValue({ secret: 'JBSWY3DPEHPK3PXP', otpauth_uri: 'x' })
    vi.mocked(api.confirmTotp).mockResolvedValue({
      recovery_codes: ['aaaa-1111', 'bbbb-2222'],
    } as never)
    wrapRouted(<SecurityPane />, seed)
    const user = userEvent.setup()
    // The current session has no ⋯ (it can't be signed out from here).
    expect(await screen.findByText('Firefox on Windows')).toBeInTheDocument()
    expect(screen.getByText('This session')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Actions for Firefox/ })).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Set up…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Scan this code' })
    expect(dialog).toHaveTextContent('Step 1 of 3')
    await user.click(within(dialog).getByRole('button', { name: 'Next' }))
    const input = await screen.findByRole('textbox', { name: 'Code from the app' })
    await user.type(input, '12345')
    expect(api.confirmTotp).not.toHaveBeenCalled()
    await user.type(input, '6')
    expect(api.confirmTotp).toHaveBeenCalledWith('JBSWY3DPEHPK3PXP', '123456')
    const codes = await screen.findByRole('dialog', { name: 'Save your recovery codes' })
    expect(within(codes).getByRole('list', { name: 'Recovery codes' })).toHaveTextContent(
      'aaaa-1111',
    )
    const done = within(codes).getByRole('button', { name: 'Done' })
    expect(done).toBeDisabled()
    await user.click(within(codes).getByRole('checkbox', { name: 'I saved these codes' }))
    expect(done).toBeEnabled()
  })

  it('asks to confirm identity as a step inside the same dialog, then continues', async () => {
    let fresh = false
    vi.mocked(api.reauthWithPassword).mockImplementation(async () => {
      fresh = true
      return { status: 'authenticated' }
    })
    vi.mocked(api.regenerateRecoveryCodes).mockImplementation(() =>
      withReauth(async () => {
        if (!fresh) throw new ApiError(401, 'confirm', 'reauth_required')
        return { recovery_codes: ['cccc-3333'] }
      }),
    )
    wrapRouted(<SecurityPane />, [...seed, [['me'], { ...ME, user: { ...USER, totp: true } }]])
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Regenerate…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Regenerate recovery codes' })
    await user.click(within(dialog).getByRole('button', { name: 'Regenerate codes' }))
    // One modal: the step replaces the dialog body.
    expect(await within(dialog).findByText('Confirm it’s you')).toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    await user.type(within(dialog).getByLabelText('Password'), 'correct horse battery')
    await user.type(within(dialog).getByLabelText('Authenticator code'), '123456')
    await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
    expect(await within(dialog).findByText('cccc-3333')).toBeInTheDocument()
    expect(api.reauthWithPassword).toHaveBeenCalledWith('correct horse battery', '123456')
  })

  it('hints password strength as you type', () => {
    expect(passwordHint('')).toMatch(/At least 15/)
    expect(passwordHint('short')).toBe('10 more characters.')
    expect(passwordHint('fifteen chars!!')).toMatch(/Strong|Good/)
    expect(passwordHint('abcdefghijklmnop')).toMatch(/^Good/)
  })
})

describe('Profile', () => {
  it('shows the account creation date in the aside', async () => {
    wrapRouted(<ProfilePane />, [
      [['me'], { ...ME, user: { ...USER, created_at: '2025-03-04T10:00:00Z' } }],
      [['setup-status'], { passkeys: false, totp: true, email: false }],
    ])
    expect(await screen.findByText('Account created')).toBeInTheDocument()
    expect(screen.getByText(/2025/)).toBeInTheDocument()
  })
})

describe('step-up', () => {
  it('confirms identity once on reauth_required and retries; cancelling reports it', async () => {
    const fn = vi
      .fn()
      .mockRejectedValueOnce(new ApiError(401, 'confirm', 'reauth_required'))
      .mockResolvedValueOnce('ok')
    const ask = vi.fn().mockResolvedValue(true)
    const off = registerReauth(ask)
    await expect(withReauth(fn)).resolves.toBe('ok')
    expect(ask).toHaveBeenCalledTimes(1)
    expect(fn).toHaveBeenCalledTimes(2)

    ask.mockResolvedValue(false)
    fn.mockRejectedValueOnce(new ApiError(401, 'confirm', 'reauth_required'))
    await expect(withReauth(fn)).rejects.toMatchObject({ type: 'reauth_cancelled' })
    // Other errors pass through untouched.
    fn.mockRejectedValueOnce(new ApiError(403, 'no', 'forbidden'))
    await expect(withReauth(fn)).rejects.toMatchObject({ status: 403 })
    off()
  })
})

describe('helpers', () => {
  it('base64url round trip', () => {
    const bytes = new Uint8Array([0, 251, 255, 62, 63, 1])
    expect(bytesToB64u(bytes)).toBe('APv_Pj8B')
    expect([...b64uToBytes('APv_Pj8B')]).toEqual([...bytes])
  })

  it('holds() follows the scope hierarchy; canAssign never above the actor', () => {
    const analyst = [
      'stats:read',
      'goals:write',
      'funnels:write',
      'segments:write',
      'dashboards:write',
      'annotations:write',
    ]
    expect(api.holds(analyst, 'config:write')).toBe(true)
    expect(api.holds(analyst, 'sites:read')).toBe(true)
    expect(api.holds(['stats:read'], 'config:write')).toBe(false)
    expect(api.canAssign(ROLES[0], ['org:read', 'members:manage'])).toBe(false)
    expect(api.canAssign(ROLES[1], ['org:read', 'members:manage'])).toBe(true)
  })

  it('QR: version 1-M layout, format bits for level M, too long → null', () => {
    const m = encodeQr('otpauth://totp/adnek:a@b.co?secret=JBSWY3DPEHPK3PXP&issuer=adnek')
    expect(m).not.toBeNull()
    const q = m as boolean[][]
    expect(q.length).toBe(4 * 5 + 17) // 67 bytes → version 5 at level M
    // Finder pattern corners and the dark module.
    for (const [x, y] of [
      [0, 0],
      [6, 6],
      [q.length - 1, 0],
      [0, q.length - 1],
    ] as const) {
      expect(q[y]?.[x]).toBe(true)
    }
    expect(q[q.length - 8]?.[8]).toBe(true)
    // Format bits (row 8, x 0..5) unmasked with 0x5412 start with level M = 00.
    const bits = [0, 1, 2, 3, 4, 5].map((x) => (q[8]?.[x] ? 1 : 0))
    const top = (bits[0] ?? 0) ^ 1 // 0x5412 bit 14 = 1
    const next = (bits[1] ?? 0) ^ 0 // bit 13 = 0
    expect([top, next]).toEqual([0, 0])
    expect(encodeQr('x'.repeat(214))).toBeNull()
  })
})

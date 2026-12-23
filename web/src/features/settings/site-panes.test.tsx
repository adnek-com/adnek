import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  useParams,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { keys } from '@/lib/api/keys'
// Panes are lazy chunks: load the ones rendered here up front, so a slow transform can't time out findBy.
import '../goals/goals-pane'
import '../privacy/org-privacy-pane'
import '../privacy/privacy-pane'
import '../sites/features-pane'
import '../sites/site-general-pane'
import '../tracking/keys-pane'
import '../tracking/store-pane'
import { SettingsPage } from './settings'
import { installGuides } from './tracking'
import { dnsRecords } from './tracking-domain'

// Radix measures with ResizeObserver, which jsdom lacks.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const http = vi.hoisted(() => ({
  GET: vi.fn(),
  POST: vi.fn(),
  PATCH: vi.fn(),
  PUT: vi.fn(),
  DELETE: vi.fn(),
}))
vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return {
    ...m,
    api: http,
    // statsQuery calls the module's own api; route it through the mock too.
    statsQuery: (q: Parameters<typeof m.statsQuery>[0]) => ({
      ...m.statsQuery(q),
      queryFn: () => m.unwrap(http.POST('/api/v1/query', { body: q })),
    }),
  }
})
const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })
const echo = (base: object) => (_path: string, init: { body: object }) =>
  ok({ ...base, ...init.body })

const SITE = {
  id: 1,
  org_id: 7,
  name: 'Shop',
  domain: 'shop.example',
  timezone: 'Europe/Berlin',
  currency: 'EUR',
  first_event_at: '2026-11-10T10:00:00Z',
  last_event_at: new Date().toISOString(),
  visitor_log_enabled: true,
  tracking_host: '',
  tracking_host_strict: false,
  tracking_host_verified: false,
  kind: 'website',
  features: ['behavior', 'internal_search', 'insights'],
}
const PRIVACY = {
  retention_months: 25,
  respect_dnt: true,
  store_ip_none: false,
  excluded_ips: ['203.0.113.7', '10.0.0.0/8'],
  excluded_user_agents: [],
  excluded_query_params: ['ref'],
  allowed_hosts: [],
  default_excluded_query_params: ['email', 'token', 'session'],
  retention_ran_at: null,
  accept_without_key: true,
}
const goal = (id: number, name: string, archived = false) => ({
  id,
  site_id: 1,
  name,
  match_type: 'path_equals',
  match_value: `/${name.toLowerCase()}`,
  value: null,
  archived,
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
})
const ALL_SITE_PERMS = ['sites:read', 'sites:manage', 'sites:delete', 'goals:write', 'stats:read']

function renderAt(
  url: string,
  permissions = ALL_SITE_PERMS,
  site: typeof SITE = SITE,
  sites: (typeof SITE)[] = [site],
) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { staleTime: Number.POSITIVE_INFINITY, retry: false },
      mutations: { retry: false },
    },
  })
  const org = { id: 7, name: 'Acme', role: 'admin', permissions }
  qc.setQueryData(['me'], { credential_type: 'session', user: { id: 1 }, orgs: [org] })
  qc.setQueryData(['sites'], { sites })
  qc.setQueryData(['site', 1], site)
  qc.setQueryData(['privacy', 1], PRIVACY)
  qc.setQueryData(keys.goals(1), { goals: [goal(1, 'Signup'), goal(2, 'Old', true)] })
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <Outlet />
        </TooltipProvider>
      </QueryClientProvider>
    ),
  })
  const paneRoute = createRoute({
    getParentRoute: () => root,
    path: '/settings/$pane',
    component: function Pane() {
      return <SettingsPage pane={(useParams({ strict: false }) as { pane: string }).pane} />
    },
  })
  const router = createRouter({
    routeTree: root.addChildren([paneRoute]),
    history: createMemoryHistory({ initialEntries: [url] }),
  })
  render(<RouterProvider router={router} />)
  return { qc, router }
}

beforeEach(() => {
  for (const f of Object.values(http)) f.mockReset()
  http.POST.mockImplementation(() => ok({ columns: [], rows: [] }))
  // Refetches stay pending, so the seeded cache (and what mutations write into it) is what renders.
  http.GET.mockImplementation(() => new Promise(() => {}))
})

describe('Site › General', () => {
  it('edits in place: inline validation, SaveBar, Ctrl S saves only valid changes', async () => {
    http.PATCH.mockImplementation(echo(SITE))
    renderAt('/settings/general')
    const user = userEvent.setup()
    const domain = await screen.findByRole('textbox', { name: 'Domain' })
    expect(document.querySelector('[data-savebar]')).toBeNull()

    await user.clear(domain)
    await user.type(domain, 'not a domain')
    expect(screen.getByRole('alert')).toHaveTextContent('is not a domain')
    expect(document.querySelector('[data-savebar]')).toHaveTextContent('Unsaved changes in Details')
    await user.keyboard('{Control>}s{/Control}')
    expect(http.PATCH).not.toHaveBeenCalled()
    expect(domain).toHaveFocus()

    await user.clear(domain)
    await user.type(domain, 'shop2.example')
    await user.keyboard('{Control>}s{/Control}')
    expect(http.PATCH).toHaveBeenCalledWith(
      '/api/v1/sites/{id}',
      expect.objectContaining({ body: { domain: 'shop2.example' } }),
    )
    await waitFor(() => expect(document.querySelector('[data-savebar]')).toBeNull())
    expect(screen.getByRole('heading', { name: 'About this website' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Delete website…' })).toBeInTheDocument()
  })

  it('is read-only without sites:manage: no fields, no danger zone', async () => {
    renderAt('/settings/general', ['stats:read'])
    expect(
      await screen.findByText('You can view these settings. Ask an admin to change them.'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Delete website…' })).toBeNull()
    expect(screen.queryByRole('switch', { name: /Visitor log/ })).toBeNull()
    expect(screen.getByText('shop.example')).toBeInTheDocument()
  })

  it('commits the visitor-log switch at once (no SaveBar) and announces it', async () => {
    http.PATCH.mockImplementation(echo(SITE))
    renderAt('/settings/general')
    const user = userEvent.setup()
    const visitorLog = await screen.findByRole('switch', { name: /Visitor log/ })
    expect(visitorLog).toBeChecked()
    await user.click(visitorLog)
    await waitFor(() =>
      expect(http.PATCH).toHaveBeenCalledWith('/api/v1/sites/{id}', {
        params: { path: { id: 1 } },
        body: { visitor_log_enabled: false },
      }),
    )
    await waitFor(() =>
      expect(screen.getByRole('switch', { name: /Visitor log/ })).not.toBeChecked(),
    )
    expect(screen.getAllByText('Visitor log off').length).toBeGreaterThan(0)
    expect(document.querySelector('[data-savebar]')).toBeNull()
  })
})

describe('Site › Features', () => {
  it('turns a module on at once and suggests modules whose data shows up', async () => {
    http.PATCH.mockImplementation(echo(SITE))
    http.POST.mockImplementation((path: string) =>
      path === '/api/v1/query'
        ? ok({
            columns: [
              { id: 'orders', kind: 'metric', type: 'number' },
              { id: 'content_impressions', kind: 'metric', type: 'number' },
              { id: 'vitals_samples', kind: 'metric', type: 'number' },
            ],
            rows: [[12, 0, 0]],
          })
        : ok({}),
    )
    renderAt('/settings/features')
    const user = userEvent.setup()
    expect(await screen.findByText(/12 orders in the last 30 days/)).toBeInTheDocument()
    expect(screen.queryByText(/content views in the last 30 days/)).toBeNull()
    const ecommerce = screen.getByRole('switch', { name: /Ecommerce/ })
    expect(ecommerce).not.toBeChecked()
    expect(screen.getByRole('switch', { name: /Internal search/ })).toBeChecked()
    await user.click(ecommerce)
    await waitFor(() =>
      expect(http.PATCH).toHaveBeenCalledWith('/api/v1/sites/{id}', {
        params: { path: { id: 1 } },
        body: { features: ['ecommerce', 'behavior', 'internal_search', 'insights'] },
      }),
    )
    expect((await screen.findAllByText('Ecommerce on')).length).toBeGreaterThan(0)
  })
})

describe('Site › Tracking & snippets', () => {
  it('switches the install code by platform; the site comes from the switcher (B28)', async () => {
    renderAt('/settings/tracking')
    const user = userEvent.setup()
    const platform = await screen.findByRole('radiogroup', { name: 'Platform' })
    expect(screen.queryByRole('combobox', { name: 'Site' })).toBeNull()
    await user.click(within(platform).getByRole('radio', { name: 'WordPress' }))
    expect(screen.getByText(/add_action\('wp_head'/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Show snippet' }))
    expect(
      screen.getByRole('dialog', { name: 'Opt-out for your privacy policy' }),
    ).toBeInTheDocument()
  })

  it('builds the guides from adnek.js and the Matomo endpoint', () => {
    const snippet = '<script defer src="https://a.example/adnek.js" data-site="4"></script>'
    const g = Object.fromEntries(
      installGuides(4, snippet, 'https://a.example').map((x) => [x.id, x.code]),
    )
    expect(g.html).toBe(snippet)
    expect(g.gtm).toBe(g.html)
    expect(g.wordpress).toContain("add_action('wp_head'")
    expect(g.react).toContain('data-site="4"')
    expect(g.matomo).toContain("'https://a.example/matomo.php'")
    expect(g.matomo).toContain("['setSiteId', '4']")
  })
})

describe('Site › Tracking & snippets › Tracking domain', () => {
  const setup = (host: string) => ({
    tracking_host: host,
    tracking_host_strict: false,
    tracking_host_verified: true,
    record_name: host ? `_adnek-challenge.${host}` : '',
    record_value: host ? 'adnek-verification=tok' : '',
    admin_host: 'adnek.example.net',
    public_ips: ['203.0.113.10', '2001:db8::10'],
    snippet: '',
    csp: host ? `script-src https://${host}; connect-src https://${host}` : '',
  })

  it('saves the host (validated inline), then shows DNS, the first-party data flow and the new snippet', async () => {
    http.PATCH.mockImplementation(echo(SITE))
    const { qc } = renderAt('/settings/tracking')
    qc.setQueryData(['tracking-setup', 1], setup(''))
    const user = userEvent.setup()
    const input = await screen.findByRole('textbox', { name: 'Tracking domain' })
    expect(screen.queryByRole('switch', { name: /Accept events only/ })).toBeDisabled()
    expect(screen.getByText(/send data to/)).toHaveTextContent('adnek.example.net')

    await user.type(input, 'not a host')
    expect(screen.getByRole('alert')).toHaveTextContent('is not a host name')
    await user.keyboard('{Control>}s{/Control}')
    expect(http.PATCH).not.toHaveBeenCalled()
    await user.clear(input)
    await user.type(input, 'adnek.example.net')
    expect(screen.getByRole('alert')).toHaveTextContent('is this adnek instance')

    await user.clear(input)
    await user.type(input, 'Analytics.Shop.Example')
    expect(screen.getByText('Saved as analytics.shop.example')).toBeInTheDocument()
    await user.keyboard('{Control>}s{/Control}')
    expect(http.PATCH).toHaveBeenCalledWith(
      '/api/v1/sites/{id}',
      expect.objectContaining({ body: { tracking_host: 'analytics.shop.example' } }),
    )
    qc.setQueryData(['tracking-setup', 1], setup('analytics.shop.example'))
    // As if the TXT record was verified (the pending state has its own test below).
    qc.setQueryData(['sites'], {
      sites: [{ ...SITE, tracking_host: 'analytics.shop.example', tracking_host_verified: true }],
    })
    qc.setQueryData(['site', 1], {
      ...SITE,
      tracking_host: 'analytics.shop.example',
      tracking_host_verified: true,
      snippet:
        '<script defer src="https://analytics.shop.example/adnek.js" data-site="1"></script>',
    })
    expect(await screen.findByText(/Visitors’ browsers send data only to/)).toHaveTextContent(
      'Visitors’ browsers send data only to analytics.shop.example (same domain as shop.example). No third-party services are involved.',
    )
    expect(
      // CodeBlock renders one span per token (m4): match the whole <code>.
      screen.getByText(
        (_, el) =>
          el?.tagName === 'CODE' &&
          el.textContent ===
            'script-src https://analytics.shop.example; connect-src https://analytics.shop.example',
      ),
    ).toBeInTheDocument()
    expect(
      // CodeBlock renders one span per token (m4): match the whole <code>.
      screen.getByText(
        (_, el) =>
          el?.tagName === 'CODE' &&
          el.textContent ===
            '<script defer src="https://analytics.shop.example/adnek.js" data-site="1"></script>',
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        (_, el) =>
          el?.tagName === 'CODE' &&
          /analytics\.shop\.example\.\s+A\s+203\.0\.113\.10/.test(el.textContent ?? ''),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('switch', { name: /Accept events only via analytics.shop.example/ }),
    ).toBeEnabled()
  })

  it('shows the server’s 409 inline', async () => {
    http.PATCH.mockImplementation(() =>
      Promise.resolve({
        error: {
          title: 'Conflict',
          status: 409,
          detail: 'this tracking host is used by another organization',
        },
        response: new Response(null, { status: 409 }),
      }),
    )
    renderAt('/settings/tracking')
    const user = userEvent.setup()
    await user.type(
      await screen.findByRole('textbox', { name: 'Tracking domain' }),
      'a.shop.example',
    )
    await user.keyboard('{Control>}s{/Control}')
    expect(await screen.findByRole('alert')).toHaveTextContent('used by another organization')
  })

  it('runs the server-side check and lists each step', async () => {
    http.POST.mockImplementation((path: string) =>
      path === '/api/v1/sites/{id}/tracking-host/check'
        ? ok({
            host: 'analytics.shop.example',
            addresses: ['203.0.113.10'],
            cname: '',
            ok: false,
            dns: { ok: true, message: 'analytics.shop.example resolves to 203.0.113.10.' },
            tls: { ok: true, message: 'HTTPS works with a valid certificate.' },
            instance: { ok: false, message: 'The host is not routed to adnek.' },
          })
        : ok({ columns: [], rows: [] }),
    )
    const { qc } = renderAt('/settings/tracking')
    const withHost = {
      ...SITE,
      tracking_host: 'analytics.shop.example',
      tracking_host_verified: true,
    }
    qc.setQueryData(['sites'], { sites: [withHost] })
    qc.setQueryData(['site', 1], withHost)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Check' }))
    const results = await screen.findByRole('list', { name: 'Check results' })
    expect(results).toHaveTextContent('DNS: OK.')
    expect(results).toHaveTextContent('HTTPS certificate: OK.')
    expect(results).toHaveTextContent(
      'Reaches this instance: Not OK. The host is not routed to adnek.',
    )
  })

  it('shows a pending host’s TXT record, keeps the check off and verifies it', async () => {
    http.POST.mockImplementation((path: string) =>
      path === '/api/v1/sites/{id}/tracking-host/verify'
        ? ok(setup('analytics.shop.example'))
        : ok({ columns: [], rows: [] }),
    )
    const { qc } = renderAt('/settings/tracking')
    const pending = { ...SITE, tracking_host: 'analytics.shop.example' }
    qc.setQueryData(['sites'], { sites: [pending] })
    qc.setQueryData(['site', 1], pending)
    qc.setQueryData(['tracking-setup', 1], {
      ...setup('analytics.shop.example'),
      tracking_host_verified: false,
    })
    expect(await screen.findByText('Not verified yet')).toBeInTheDocument()
    expect(
      screen.getByText(
        (_, el) =>
          el?.tagName === 'CODE' &&
          el.textContent ===
            '_adnek-challenge.analytics.shop.example  TXT  "adnek-verification=tok"',
      ),
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Check' })).toBeDisabled()
    expect(screen.getByText(/send data to/)).toHaveTextContent('adnek.example.net')
    await userEvent.setup().click(screen.getByRole('button', { name: 'Verify' }))
    expect(http.POST).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/tracking-host/verify',
      expect.objectContaining({ params: { path: { id: 1 } } }),
    )
  })

  it('formats DNS records per address family, or names the admin host', () => {
    expect(dnsRecords('t.example.com', ['203.0.113.1', '2001:db8::1'], 'a.example.net')).toBe(
      't.example.com.  A     203.0.113.1\nt.example.com.  AAAA  2001:db8::1',
    )
    expect(dnsRecords('t.example.com', [], 'a.example.net')).toContain(
      '<IPv4 address of a.example.net>',
    )
  })
})

describe('Site › Privacy', () => {
  it('commits switches at once and edits lists in a dialog; no SaveBar', async () => {
    http.PATCH.mockImplementation(echo(PRIVACY))
    renderAt('/settings/privacy')
    const user = userEvent.setup()
    const dnt = await screen.findByRole('switch', { name: /Honor Do Not Track/ })
    await user.click(dnt)
    expect(http.PATCH).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/privacy',
      expect.objectContaining({ body: { respect_dnt: false } }),
    )
    expect(await screen.findByText('Do Not Track and GPC ignored')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Save changes/ })).toBeNull()

    expect(screen.getByText('2 of 100')).toBeInTheDocument()
    expect(screen.getByText('Plus 3 always-removed names like email, token, session.'))
    await user.click(screen.getByRole('button', { name: /^Edit\s?ip addresses…$/i }))
    const dialog = screen.getByRole('dialog', { name: 'Edit excluded IP addresses' })
    await user.type(within(dialog).getByRole('textbox', { name: 'IP address or range 2' }), 'x')
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(within(dialog).getByText(/Not an IP address/)).toBeInTheDocument()
    expect(http.PATCH).toHaveBeenCalledTimes(1)
    await user.keyboard('{Backspace}')
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(http.PATCH).toHaveBeenLastCalledWith(
      '/api/v1/sites/{id}/privacy',
      expect.objectContaining({ body: { excluded_ips: ['203.0.113.7', '10.0.0.0/8'] } }),
    )
  })
})

describe('Site › Goals', () => {
  it('lists goals with an Active · Archived filter', async () => {
    renderAt('/settings/goals')
    expect(await screen.findByText('Signup')).toBeInTheDocument()
    expect(screen.queryByText('Old')).toBeNull()
    expect(screen.getByText('Active 1')).toBeInTheDocument()
    expect(screen.getByText('Archived 1')).toBeInTheDocument()
  })

  it('?action=new opens the sheet; dirty Esc asks inline; create focuses the new row', async () => {
    http.POST.mockImplementation((path: string, init: { body: object }) =>
      path === '/api/v1/sites/{id}/goals'
        ? ok({ ...goal(9, 'x'), ...init.body })
        : ok({ columns: [], rows: [] }),
    )
    renderAt('/settings/goals?action=new')
    const user = userEvent.setup()
    const name = await screen.findByRole('textbox', { name: 'Name' })
    await user.type(name, 'Pricing')
    await user.type(screen.getByRole('textbox', { name: 'Path' }), '/pricing')

    await user.keyboard('{Escape}')
    expect(screen.getByText('Discard changes?')).toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    await user.click(screen.getByRole('button', { name: 'Keep editing' }))

    await user.click(name)
    await user.keyboard('{Control>}s{/Control}')
    expect(http.POST).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/goals',
      expect.objectContaining({
        body: { name: 'Pricing', match_type: 'path_equals', match_value: '/pricing' },
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(screen.getByText('Pricing').closest('button')).toHaveFocus())
  })
})

describe('Error tracking settings', () => {
  const key = (id: number, name: string, extra: object = {}) => ({
    id,
    name,
    last4: `k${id}z9`,
    allowed_origins: [],
    created_at: '2026-12-01T10:00:00Z',
    created_by: 1,
    last_used_at: null,
    revoked_at: null,
    ...extra,
  })

  it('names the errors feature and the release attributes in Tracking & snippets', async () => {
    const { qc } = renderAt('/settings/tracking')
    const errorsOn = { ...SITE, features: [...SITE.features, 'errors'] }
    qc.setQueryData(['site', 1], errorsOn)
    qc.setQueryData(['sites'], { sites: [errorsOn] })
    expect(await screen.findByText('Release and environment of errors')).toBeInTheDocument()
    expect(screen.getByText(/Errors, Heartbeat/)).toBeInTheDocument()
    expect(screen.getByText('data-release="…"')).toBeInTheDocument()
  })

  it('commits “Accept events without a key” at once with its consequence', async () => {
    http.PATCH.mockImplementation(echo(PRIVACY))
    renderAt('/settings/privacy')
    const user = userEvent.setup()
    const sw = await screen.findByRole('switch', { name: /Accept events without a key/ })
    expect(screen.getByText(/Off: events without a key are dropped\./)).toBeVisible()
    await user.click(sw)
    expect(http.PATCH).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/privacy',
      expect.objectContaining({ body: { accept_without_key: false } }),
    )
    expect(await screen.findByText('Events without a key are dropped')).toBeInTheDocument()
  })

  it('lists keys; New key validates origins, then shows the key once with its snippet use', async () => {
    http.POST.mockImplementation((path: string, init: { body: object }) =>
      path === '/api/v1/sites/{id}/keys'
        ? ok({ ...key(3, ''), ...init.body, key: 'adkw_secretvalue1234' })
        : ok({ columns: [], rows: [] }),
    )
    const { qc } = renderAt('/settings/keys')
    qc.setQueryData(['site-keys', 1], {
      keys: [
        key(1, 'Website snippet', { allowed_origins: ['https://shop.example'] }),
        key(2, 'Old app', { revoked_at: '2026-12-05T10:00:00Z' }),
      ],
    })
    expect(await screen.findByText('Website snippet')).toBeInTheDocument()
    // Phone rows: the key once (name cell), the origins as the second line; the ⋯ always shown.
    expect(screen.getAllByText(/adkw_…k1z9/)).toHaveLength(1)
    expect(screen.getByText('https://shop.example')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Actions for Website snippet (adkw_…k1z9)' }),
    ).not.toHaveClass('opacity-0')
    expect(screen.getAllByText('Revoked').length).toBeGreaterThan(0)

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'New key' }))
    const dialog = screen.getByRole('dialog', { name: 'New publishable key' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'iOS app')
    const origins = within(dialog).getByRole('textbox', { name: 'Allowed origins' })
    await user.type(origins, 'shop.example')
    await user.click(within(dialog).getByRole('button', { name: 'Create key' }))
    expect(within(dialog).getByText(/is not an origin/)).toBeInTheDocument()
    expect(http.POST).not.toHaveBeenCalledWith('/api/v1/sites/{id}/keys', expect.anything())
    await user.clear(origins)
    await user.type(
      origins,
      'https://Shop.example:443/, http://app.shop.example:80, https://x.example:8443',
    )
    await user.click(within(dialog).getByRole('button', { name: 'Create key' }))
    expect(http.POST).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/keys',
      expect.objectContaining({
        body: {
          name: 'iOS app',
          // Default ports go, like the API's NormalizeKey; others stay.
          allowed_origins: [
            'https://shop.example',
            'http://app.shop.example',
            'https://x.example:8443',
          ],
        },
      }),
    )
    const shown = await screen.findByRole('dialog', { name: 'Key created' })
    expect(within(shown).getByText('adkw_secretvalue1234')).toBeInTheDocument()
    expect(
      within(shown).getByText(/data-api=".*\/api\/event\?key=adkw_secretvalue1234"/),
    ).toBeInTheDocument()
    // The plaintext key is not kept in the mutation cache once the form is gone (only the dialog has it).
    await waitFor(() =>
      expect(
        qc
          .getMutationCache()
          .getAll()
          .some((m) => JSON.stringify(m.state.data ?? '').includes('adkw_secretvalue1234')),
      ).toBe(false),
    )
  })

  it('hides key editing without sites:manage', async () => {
    const { qc } = renderAt('/settings/keys', ['sites:read', 'stats:read'])
    qc.setQueryData(['site-keys', 1], { keys: [key(1, 'Website snippet')] })
    expect(await screen.findByText('Website snippet')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'New key' })).toBeNull()
    expect(screen.queryByRole('button', { name: /actions/i })).toBeNull()
  })
})

describe('App › Tracking › Store notifications', () => {
  const APP = { ...SITE, name: 'Shop app', domain: 'com.example.shop', kind: 'app' }

  it('is listed for apps only', async () => {
    renderAt('/settings/keys')
    expect(await screen.findByRole('heading', { name: 'Tracking' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Setup checklist' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Stores' })).toBeNull()
  })

  it('turns a store on and shows its URL once', async () => {
    http.PUT.mockImplementation(() =>
      ok({
        store: 'apple',
        enabled: true,
        service_account: '',
        created_at: '2026-12-15T10:00:00Z',
        last_received_at: null,
        url: 'https://adnek.example/api/v1/store/apple/secrettoken',
      }),
    )
    const { qc } = renderAt('/settings/store', ALL_SITE_PERMS, APP)
    qc.setQueryData(['store-endpoints', 1], {
      endpoints: [
        {
          store: 'google',
          enabled: false,
          service_account: '',
          created_at: '2026-12-01T10:00:00Z',
          last_received_at: null,
        },
      ],
    })
    expect(await screen.findByText('App Store')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Stores' })).toBeInTheDocument()
    expect(screen.getAllByText('Paused').length).toBeGreaterThan(0) // Google Play
    // Saved before the service account was required: refused until one is set, so the pane says so.
    expect(
      screen.getByText(
        'Google Play notifications are refused: enter the service account of the Pub/Sub push subscription.',
      ),
    ).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Actions for App Store' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Turn on…' }))
    const dialog = screen.getByRole('dialog', { name: 'Turn on App Store notifications' })
    await user.click(within(dialog).getByRole('button', { name: 'Create URL' }))
    expect(http.PUT).toHaveBeenCalledWith(
      '/api/v1/sites/{id}/store-endpoints/{store}',
      expect.objectContaining({ params: { path: { id: 1, store: 'apple' } }, body: {} }),
    )
    const shown = await screen.findByRole('dialog', { name: 'App Store URL created' })
    expect(
      within(shown).getByText('https://adnek.example/api/v1/store/apple/secrettoken'),
    ).toBeInTheDocument()
  })

  it('requires the Google service account', async () => {
    const { qc } = renderAt('/settings/store', ALL_SITE_PERMS, APP)
    qc.setQueryData(['store-endpoints', 1], { endpoints: [] })
    expect(await screen.findByText('Google Play')).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Actions for Google Play' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Turn on…' }))
    const dialog = screen.getByRole('dialog', { name: 'Turn on Google Play notifications' })
    await user.click(within(dialog).getByRole('button', { name: 'Create URL' }))
    expect(within(dialog).getByRole('alert')).toHaveTextContent('Enter an e-mail address.')
    expect(http.PUT).not.toHaveBeenCalled()
  })
})

describe('site panes without a website or app', () => {
  it.each(['general', 'features', 'tracking', 'goals', 'alerts', 'privacy'])(
    '/settings/%s shows the one shared state with the add actions',
    async (pane) => {
      renderAt(`/settings/${pane}`, ['sites:read', 'sites:create'], SITE, [])
      expect(
        await screen.findByRole('heading', { name: 'No websites or apps yet' }),
      ).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Add website' })).toHaveAttribute(
        'href',
        '/sites/new',
      )
      expect(screen.getByRole('link', { name: 'Add app' })).toHaveAttribute(
        'href',
        '/sites/new?kind=app',
      )
      // Nothing behind the section tabs, so none are shown.
      expect(screen.queryByRole('navigation')).toBeNull()
    },
  )

  it('offers no add action without sites:create', async () => {
    renderAt('/settings/goals', ['sites:read'], SITE, [])
    expect(
      await screen.findByRole('heading', { name: 'No websites or apps yet' }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('link')).toBeNull()
  })
})

describe('Organization › Privacy below two websites or apps', () => {
  it('says in one line that recognition needs two or more', async () => {
    renderAt('/settings/org-privacy', ['org:read', 'sites:read'])
    expect(
      await screen.findByText(
        'Recognizing visitors across websites and apps needs two or more websites or apps.',
      ),
    ).toBeInTheDocument()
    expect(screen.queryByRole('switch')).toBeNull()
  })
})

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { SaveBar } from '@/components/settings/save-bar'
import { TooltipProvider } from '@/components/ui/tooltip'
import { SSOPane, type SSOSettings } from './sso'
import { ssoErrorText } from './sso-start'

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const ORG = {
  id: 7,
  name: 'Acme',
  role: 'owner',
  visitor_data: false,
  sso_required: false,
  permissions: ['org:read', 'members:read', 'members:manage', 'security:manage'],
}
const SETTINGS: SSOSettings = {
  callback_url: 'https://adnek.example/api/v1/auth/sso/callback',
  saml_entity_id: 'https://adnek.example/api/v1/auth/sso/saml/7/metadata',
  saml_acs_url: 'https://adnek.example/api/v1/auth/sso/saml/7/acs',
  id_jag_audience: 'https://adnek.example',
  connection: {
    type: 'oidc',
    id_jag_enabled: false,
    issuer: 'https://login.microsoftonline.com/t/v2.0',
    client_id: 'adnek',
    client_secret_set: true,
    allowed_domains: [],
    jit_enabled: true,
    default_role: 'viewer',
    groups_claim: 'groups',
    role_mapping: [{ group: 'admins', role: 'admin' }],
    enabled: true,
    updated_at: '2026-12-11T00:00:00Z',
    saml_metadata_url: '',
    saml_metadata_at: null,
    saml_sso_url: '',
    saml_signing_certs: 0,
    saml_cert_expires: null,
    email_attribute: '',
    sign_requests: false,
    mfa_trust: 'evidence',
    mfa_values: [],
  },
  required: false,
  domains: [
    {
      domain: 'acme.example',
      verified: false,
      verified_at: null,
      record_name: '_adnek-challenge.acme.example',
      record_value: 'adnek-verification=tok',
    },
  ],
}

function renderPane(settings: SSOSettings) {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  qc.setQueryData(['me'], { credential_type: 'session', user: { id: 1 }, orgs: [ORG] })
  qc.setQueryData(['org', 7, 'sso'], settings)
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <SaveBar />
          <SSOPane />
        </TooltipProvider>
      </QueryClientProvider>
    ),
  })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(<RouterProvider router={router} />)
}

describe('Single sign-on pane', () => {
  it('shows the redirect URI, the DNS record of an unverified domain and keeps SSO-required off', async () => {
    renderPane(SETTINGS)
    expect(await screen.findByText(SETTINGS.callback_url)).toBeInTheDocument()
    expect(screen.getByText(/_adnek-challenge\.acme\.example/)).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: /Require single sign-on/ })).toBeDisabled()
    expect(screen.getByDisplayValue('admins')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Test sign-in' })).toHaveAttribute(
      'href',
      '/api/v1/auth/sso/start?test=1&org=7',
    )
  })

  it('allows requiring SSO once a domain is verified', async () => {
    renderPane({ ...SETTINGS, domains: SETTINGS.domains.map((d) => ({ ...d, verified: true })) })
    expect(await screen.findByRole('switch', { name: /Require single sign-on/ })).toBeEnabled()
  })

  it('explains every callback error without revealing accounts', () => {
    for (const code of [
      'unavailable',
      'state',
      'idp',
      'email_unverified',
      'domain',
      'no_account',
      'token',
      'x',
    ]) {
      expect(ssoErrorText(code)).not.toMatch(/no account exists|not registered/i)
    }
  })
})

describe('SAML and two-step trust', () => {
  const SAML: SSOSettings = {
    ...SETTINGS,
    connection: {
      ...(SETTINGS.connection as NonNullable<SSOSettings['connection']>),
      type: 'saml',
      issuer: 'https://sts.windows.net/t/',
      client_id: '',
      client_secret_set: false,
      saml_metadata_url:
        'https://login.microsoftonline.com/t/federationmetadata/2007-06/federationmetadata.xml',
      saml_sso_url: 'https://login.microsoftonline.com/t/saml2',
      saml_signing_certs: 1,
      saml_cert_expires: '2029-01-01T00:00:00Z',
      mfa_trust: 'trust',
    },
  }

  it('shows the SP values to register, the IdP from its metadata and the chosen trust', async () => {
    renderPane(SAML)
    expect(await screen.findByText(SAML.saml_entity_id)).toBeInTheDocument()
    expect(screen.getByText(SAML.saml_acs_url)).toBeInTheDocument()
    expect(screen.getByText('https://sts.windows.net/t/')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
      'href',
      SAML.saml_entity_id,
    )
    expect(screen.getByRole('button', { name: 'Test metadata' })).toBeEnabled()
    expect(
      screen.getByRole('radio', { name: /The identity provider enforces two-step verification/ }),
    ).toBeChecked()
    expect(screen.queryByLabelText('Client secret')).not.toBeInTheDocument()
  })

  it('explains a rejected sign-in without MFA evidence', () => {
    expect(ssoErrorText('mfa')).toMatch(/two-step verification/)
  })
})

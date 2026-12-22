import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, X } from 'lucide-react'
import { type FormEvent, useEffect, useState } from 'react'
import {
  Aside,
  DangerButton,
  DangerZone,
  FactList,
  FormPage,
  Group,
  NoAccess,
  Row,
  Value,
} from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { Button, buttonVariants, IconButton } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { Input } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { api, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { formatCount, formatDay } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { errorText, holds, type MeOrg, roleLabel, useCurrentOrg, useMe } from './api'
import { ConfirmDialog, SwitchRow } from './common'
import { withReauth } from './reauth'

// Organization › Single sign-on: one OIDC or SAML connection, the org's
// verified domains, the "Require single sign-on" policy and how far the IdP is trusted for two-step verification.
// The browser flow is /api/v1/auth/sso/start → IdP → /api/v1/auth/sso/callback (OIDC) or
// /api/v1/auth/sso/saml/{org}/acs (SAML), plain redirects in internal/sso.

type S = components['schemas']
export type SSOSettings = S['SSOSettings']
type Domain = S['OrgDomain']
type Mapping = S['SSORoleMap']

const START = '/api/v1/auth/sso/start'

/** Full-page navigation into the SSO flow (redirect to the IdP and back). */
export function startSSO(p: { email?: string; returnTo?: string; reauth?: boolean }) {
  const q = new URLSearchParams()
  if (p.email) q.set('email', p.email)
  if (p.reauth) q.set('reauth', '1')
  if (p.returnTo) q.set('return_to', p.returnTo)
  window.location.assign(`${START}?${q}`)
}

/** Login error codes from the callback (/login?sso_error=…) in words. No account enumeration: none says
 * whether an address has an account. */
export function ssoErrorText(code: string): string {
  switch (code) {
    case 'unavailable':
      return t(
        'Single sign-on isn’t set up for this email domain. Sign in with your password or passkey.',
      )
    case 'state':
      return t('The sign-in took too long or was started in another tab. Try again.')
    case 'idp':
      return t(
        'Your identity provider didn’t complete the sign-in. Try again or ask your administrator.',
      )
    case 'email_unverified':
      return t('Your identity provider didn’t confirm your email address. Ask your administrator.')
    case 'domain':
      return t('Your email domain isn’t allowed for this organization’s single sign-on.')
    case 'stale':
      return t(
        'Your identity provider didn’t confirm a fresh sign-in. Try again or ask your administrator.',
      )
    case 'unverified_account':
      return t(
        'This account’s email address isn’t confirmed yet. Sign in with your password, confirm the address, then use single sign-on.',
      )
    case 'link_required':
      return t(
        'This account already has its own sign-in. Sign in with your password or passkey first, then use single sign-on to link it.',
      )
    case 'no_account':
      return t('Your account isn’t a member of this organization. Ask an owner to invite you.')
    case 'disabled':
      return t('This account is disabled. Ask your administrator.')
    case 'token':
      return t(
        'The identity provider’s answer couldn’t be verified. Ask your administrator to test the connection.',
      )
    case 'mfa':
      return t(
        'Your identity provider didn’t confirm two-step verification for this sign-in. Sign in again with your second factor, or ask your administrator.',
      )
  }
  return t('Single sign-on is misconfigured. Ask your administrator to test the connection.')
}

/** Sends the user to the org's SSO when the current org requires it and this session isn't from it. */
export function SSORequiredRedirect() {
  const org = useCurrentOrg()
  useEffect(() => {
    if (org?.sso_required) startSSO({ returnTo: window.location.pathname + window.location.search })
  }, [org?.sso_required])
  return null
}

const path = (org: number) => ({ params: { path: { org_id: org } } })
const key = (org?: number) => ['org', org, 'sso']

const useSSO = (org?: number) =>
  useQuery({
    queryKey: key(org),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/sso', path(org as number))),
    enabled: org !== undefined,
  })

async function noContent(call: Promise<{ error?: unknown; response: Response }>) {
  const { error, response } = await call
  if (!response.ok) await unwrap(Promise.resolve({ error, response }))
}

const ROLES = ['admin', 'analyst', 'viewer', 'member', 'billing'] as const
type Role = (typeof ROLES)[number]
const roleOptions = () => ROLES.map((r) => ({ value: r, label: roleLabel(r) }))

type Kind = 'oidc' | 'saml'
type Trust = 'evidence' | 'trust' | 'require'

interface Form {
  type: Kind
  issuer: string
  client_id: string
  client_secret: string
  saml_metadata_url: string
  saml_metadata_xml: string
  saml_metadata_file: string
  email_attribute: string
  sign_requests: boolean
  allowed_domains: string
  jit_enabled: boolean
  default_role: Role
  groups_claim: string
  role_mapping: Mapping[]
  enabled: boolean
  required: boolean
  mfa_trust: Trust
  mfa_values: string
  id_jag_enabled: boolean
}

const list = (v: string) =>
  v
    .split(/[\s,]+/)
    .map((d) => d.trim())
    .filter(Boolean)

const toForm = (s: SSOSettings): Form => ({
  type: s.connection?.type ?? 'oidc',
  issuer: s.connection?.type === 'saml' ? '' : (s.connection?.issuer ?? ''),
  client_id: s.connection?.client_id ?? '',
  client_secret: '',
  saml_metadata_url: s.connection?.saml_metadata_url ?? '',
  saml_metadata_xml: '',
  saml_metadata_file: '',
  email_attribute: s.connection?.email_attribute ?? '',
  sign_requests: s.connection?.sign_requests ?? false,
  mfa_trust: s.connection?.mfa_trust ?? 'evidence',
  mfa_values: (s.connection?.mfa_values ?? []).join(', '),
  allowed_domains: (s.connection?.allowed_domains ?? []).join(', '),
  jit_enabled: s.connection?.jit_enabled ?? true,
  default_role: (s.connection?.default_role as Role) ?? 'viewer',
  groups_claim: s.connection?.groups_claim ?? 'groups',
  role_mapping: s.connection?.role_mapping ?? [],
  enabled: s.connection?.enabled ?? false,
  required: s.required,
  id_jag_enabled: s.connection?.id_jag_enabled ?? false,
})

/** Result of the test sign-in, carried back in the URL by the callback. */
function testFromURL(): { ok: boolean; text: string } | undefined {
  const q = new URLSearchParams(window.location.search)
  const r = q.get('sso_test')
  if (!r) return undefined
  if (r === 'ok') {
    const mfa = q.get('mfa')
    return {
      ok: true,
      text: [
        t('Test sign-in worked: {email} would sign in as {role}. Groups received: {groups}.', {
          email: q.get('email'),
          role: roleLabel(q.get('role') ?? ''),
          groups: q.get('groups'),
        }),
        q.get('aal') === '2'
          ? mfa
            ? t('It counts as two-step verification (evidence: {evidence}).', { evidence: mfa })
            : t('It counts as two-step verification (the identity provider is trusted).')
          : t('It doesn’t count as two-step verification: the identity provider sent no evidence.'),
      ].join(' '),
    }
  }
  return { ok: false, text: `${ssoErrorText(r)} ${q.get('detail') ?? ''}`.trim() }
}

export function SSOPane() {
  const org = useCurrentOrg()
  const me = useMe().data
  const session = me?.credential_type === 'session'
  const sso = useSSO(org && holds(org.permissions, 'members:manage') ? org.id : undefined)
  const title = t('Single sign-on')
  if (me && (!org || !holds(org.permissions, 'members:manage') || !session)) {
    return (
      <FormPage title={title}>
        <NoAccess
          pane={title}
          reason={session ? t('the admin or owner role') : t('a browser sign-in')}
          signIn={!session}
        />
      </FormPage>
    )
  }
  if (!org || !sso.data) {
    return (
      <FormPage
        title={title}
        banner={
          sso.isError && (
            <Banner tone="danger">
              {t('Couldn’t load single sign-on.')} {errorText(sso.error)}
            </Banner>
          )
        }
      >
        {!sso.isError &&
          [t('Identity provider'), t('Domains')].map((g) => (
            <Group key={g} title={g}>
              <Row label="">
                <Skeleton className="h-4 w-full" />
              </Row>
            </Group>
          ))}
      </FormPage>
    )
  }
  return <SSOForm org={org} saved={sso.data} />
}

function SSOForm({ org, saved }: { org: MeOrg; saved: SSOSettings }) {
  const qc = useQueryClient()
  const canEdit = holds(org.permissions, 'security:manage')
  const readOnly = !canEdit
  const [form, setForm] = useState(() => toForm(saved))
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const [testResult, setTestResult] = useState(testFromURL)
  const [testing, setTesting] = useState(false)
  const [removing, setRemoving] = useState(false)
  const set = (p: Partial<Form>) => setForm((f) => ({ ...f, ...p }))
  useEffect(() => setForm(toForm(saved)), [saved])
  const conn = saved.connection
  const verified = saved.domains.filter((d) => d.verified).length
  const saml = form.type === 'saml'
  const savedSAML = conn?.type === 'saml'

  const savedForm = toForm(saved)
  const dirty = (Object.keys(form) as (keyof Form)[]).some(
    (k) => JSON.stringify(form[k]) !== JSON.stringify(savedForm[k]),
  )
  // SAML needs metadata: a URL, a new upload, or the upload already stored.
  const metadataMissing =
    !form.saml_metadata_url.trim() &&
    !form.saml_metadata_xml &&
    !(savedSAML && !conn?.saml_metadata_url)
  const group = useDirtyGroup(t('Single sign-on'), {
    dirty,
    invalid: saml
      ? metadataMissing
      : !form.issuer.trim() ||
        !form.client_id.trim() ||
        (!(conn?.type === 'oidc' && conn.client_secret_set) && !form.client_secret),
    saving,
    onSave: async () => {
      setSaving(true)
      setError(undefined)
      try {
        const { saml_metadata_file: _, ...rest } = form
        const body = {
          ...rest,
          allowed_domains: list(form.allowed_domains),
          role_mapping: form.role_mapping.filter((m) => m.group.trim()),
          client_secret: form.client_secret || undefined,
          groups_claim: form.groups_claim.trim() || undefined,
          saml_metadata_url: form.saml_metadata_xml ? undefined : form.saml_metadata_url.trim(),
          saml_metadata_xml: form.saml_metadata_xml || undefined,
          mfa_values: list(form.mfa_values),
        }
        const next = await withReauth(() =>
          unwrap(api.PUT('/api/v1/orgs/{org_id}/sso', { ...path(org.id), body })),
        )
        qc.setQueryData(key(org.id), next)
        toast({ title: t('Changes saved'), tone: 'success' })
      } catch (e) {
        setError(errorText(e))
      } finally {
        setSaving(false)
      }
    },
    onDiscard: () => setForm(toForm(saved)),
  })

  async function testDiscovery() {
    setTesting(true)
    try {
      const body = saml
        ? {
            type: 'saml' as const,
            saml_metadata_url: form.saml_metadata_xml ? undefined : form.saml_metadata_url.trim(),
            saml_metadata_xml: form.saml_metadata_xml || undefined,
          }
        : { issuer: form.issuer.trim() }
      const r = await withReauth(() =>
        unwrap(api.POST('/api/v1/orgs/{org_id}/sso/test', { ...path(org.id), body })),
      )
      setTestResult(
        !r.ok
          ? { ok: false, text: r.error ?? t('The test failed.') }
          : saml
            ? {
                ok: true,
                text: t(
                  'Metadata works: {entity}, {certs} signing certificates, the first expires {date}.',
                  {
                    entity: r.issuer,
                    certs: formatCount(r.keys),
                    date: formatDay((r.cert_expires ?? '').slice(0, 10), 'medium'),
                  },
                ),
              }
            : {
                ok: true,
                text: t('Discovery works: {keys} signing keys found.', { keys: r.keys }),
              },
      )
    } catch (e) {
      setTestResult({ ok: false, text: errorText(e) })
    } finally {
      setTesting(false)
    }
  }

  const ro = (v: string) => <Value>{v || '—'}</Value>
  return (
    <FormPage
      title={t('Single sign-on')}
      lede={t(
        'Members of {org} sign in through your identity provider with OpenID Connect or SAML 2.0 (Microsoft Entra ID, Google Workspace, Okta, Keycloak, ADFS, Auth0).',
        { org: org.name },
      )}
      readOnly={readOnly}
      banner={error && <Banner tone="danger">{error}</Banner>}
      aside={
        <Aside title={t('Status')}>
          <FactList
            facts={[
              {
                label: t('Connection'),
                value: conn ? (conn.enabled ? t('On') : t('Off')) : t('Not set up'),
              },
              { label: t('Verified domains'), value: verified },
              { label: t('Single sign-on required'), value: saved.required ? t('Yes') : t('No') },
            ]}
          />
          <p className="text-callout text-fg-muted">
            {t(
              'Owners can always sign in with their password or passkey, so the organization stays reachable if the identity provider is down.',
            )}
          </p>
        </Aside>
      }
    >
      {testResult && <Banner tone={testResult.ok ? 'success' : 'danger'}>{testResult.text}</Banner>}
      <Group title={t('Identity provider')}>
        <Row label={t('Protocol')}>
          {readOnly ? (
            ro(saml ? 'SAML 2.0' : 'OpenID Connect')
          ) : (
            <SegmentedControl
              label={t('Protocol')}
              value={form.type}
              onValueChange={(type) => set({ type })}
              options={[
                { value: 'oidc', label: 'OpenID Connect' },
                { value: 'saml', label: 'SAML 2.0' },
              ]}
            />
          )}
        </Row>
        {saml ? (
          <SAMLRows
            form={form}
            set={set}
            saved={saved}
            readOnly={readOnly}
            ro={ro}
            onError={setError}
          />
        ) : (
          <>
            <Row
              label={t('Redirect URI')}
              description={t('Register this at your identity provider.')}
              stacked
            >
              <CodeBlock code={saved.callback_url} label={t('Copy redirect URI')} />
            </Row>
            <Row
              label={t('Issuer URL')}
              htmlFor="sso-issuer"
              description={t('For example https://login.microsoftonline.com/<tenant-id>/v2.0')}
            >
              {readOnly ? (
                ro(form.issuer)
              ) : (
                <Input
                  id="sso-issuer"
                  type="url"
                  spellCheck={false}
                  value={form.issuer}
                  onChange={(e) => set({ issuer: e.target.value })}
                  placeholder="https://"
                />
              )}
            </Row>
            <Row label={t('Client ID')} htmlFor="sso-client">
              {readOnly ? (
                ro(form.client_id)
              ) : (
                <Input
                  id="sso-client"
                  autoComplete="off"
                  data-1p-ignore
                  data-lpignore="true"
                  spellCheck={false}
                  value={form.client_id}
                  onChange={(e) => set({ client_id: e.target.value })}
                />
              )}
            </Row>
            <Row
              label={t('Client secret')}
              htmlFor="sso-secret"
              description={
                conn?.type === 'oidc' && conn.client_secret_set
                  ? t('Stored encrypted. Leave empty to keep it.')
                  : t('Stored encrypted, never shown again.')
              }
            >
              {readOnly ? (
                ro(conn?.client_secret_set ? '••••••••' : '')
              ) : (
                <Input
                  id="sso-secret"
                  type="password"
                  // Chrome ignores "off" on password fields and fills the sign-in password (and the email into the
                  // field before it); "new-password" stops that.
                  autoComplete="new-password"
                  data-1p-ignore
                  data-lpignore="true"
                  value={form.client_secret}
                  onChange={(e) => set({ client_secret: e.target.value })}
                />
              )}
            </Row>
          </>
        )}
        {canEdit && (
          <Row
            label={t('Test the connection')}
            description={
              saml
                ? t(
                    'The metadata test reads entity ID, sign-in URL and signing certificates. A test sign-in checks the whole round trip without signing you in.',
                  )
                : t(
                    'Discovery reads the issuer’s configuration and keys. A test sign-in checks client ID, secret and redirect URI without signing you in.',
                  )
            }
          >
            <Button
              loading={testing}
              disabled={saml ? metadataMissing : !form.issuer.trim()}
              onClick={testDiscovery}
            >
              {saml ? t('Test metadata') : t('Test discovery')}
            </Button>
            {conn && !dirty && (
              <a className={buttonVariants()} href={`${START}?test=1&org=${org.id}`}>
                {t('Test sign-in')}
              </a>
            )}
          </Row>
        )}
      </Group>

      <DomainsGroup org={org.id} domains={saved.domains} canEdit={canEdit} />

      <Group title={t('Sign-up and roles')}>
        <SwitchRow
          id="sso-jit"
          label={t('Create accounts on first sign-in')}
          description={t(
            'People with an email in a verified domain join with the default role. Without it, only invited members can use single sign-on.',
          )}
          checked={form.jit_enabled}
          onChange={(v) => set({ jit_enabled: v })}
          disabled={readOnly}
        />
        <Row label={t('Default role')} htmlFor="sso-role">
          <Select
            id="sso-role"
            value={form.default_role}
            onValueChange={(v) => set({ default_role: v as Role })}
            options={roleOptions()}
            disabled={readOnly}
          />
        </Row>
        <Row
          label={saml ? t('Groups attribute') : t('Groups claim')}
          htmlFor="sso-claim"
          description={
            saml
              ? t(
                  'The assertion attribute that lists the user’s groups. Entra ID and ADFS send the claim URI ending in /claims/groups.',
                )
              : t('The ID token claim that lists the user’s groups.')
          }
        >
          {readOnly ? (
            ro(form.groups_claim)
          ) : (
            <Input
              id="sso-claim"
              spellCheck={false}
              value={form.groups_claim}
              onChange={(e) => set({ groups_claim: e.target.value })}
            />
          )}
        </Row>
        <Row
          label={t('Groups to roles')}
          description={t(
            'With mappings, the role follows the identity provider at every sign-in (the highest match wins, otherwise the default role). Owners are never changed.',
          )}
          stacked
        >
          <MappingEditor
            value={form.role_mapping}
            onChange={(role_mapping) => set({ role_mapping })}
            readOnly={readOnly}
          />
        </Row>
      </Group>

      <Group
        title={t('Two-step verification')}
        footer={t(
          'Applies where the organization requires two-step verification. Step-up for sensitive actions always asks the identity provider for a fresh sign-in.',
        )}
      >
        <Row label={t('Sign-ins through this connection')} stacked>
          <TrustPicker
            value={form.mfa_trust}
            onChange={(mfa_trust) => set({ mfa_trust })}
            disabled={readOnly}
          />
        </Row>
        <Row
          label={t('More evidence values')}
          htmlFor="sso-mfa-values"
          description={t(
            'Optional, comma-separated: {kind} values of your identity provider that also mean two-step verification.',
            { kind: saml ? 'AuthnContextClassRef' : 'acr' },
          )}
        >
          {readOnly ? (
            ro(form.mfa_values)
          ) : (
            <Input
              id="sso-mfa-values"
              spellCheck={false}
              value={form.mfa_values}
              onChange={(e) => set({ mfa_values: e.target.value })}
            />
          )}
        </Row>
      </Group>

      {!saml && (
        <Group
          title={t('AI clients')}
          footer={t(
            'Enterprise-Managed Authorization: your identity provider decides which AI clients members may use with {name}, without a consent screen in adnek. Access tokens get the scopes the member’s role and the organization’s MCP policy allow, and are recorded in the audit log.',
            { name: org.name },
          )}
        >
          <SwitchRow
            id="sso-id-jag"
            label={t('Accept identity assertion grants (ID-JAG)')}
            description={t(
              'AI clients exchange an ID-JAG from your identity provider at the token endpoint for MCP access as the member. Only members who signed in with single sign-on once.',
            )}
            checked={form.id_jag_enabled}
            onChange={(v) => set({ id_jag_enabled: v })}
            disabled={readOnly}
          />
          {form.id_jag_enabled && (
            <Row
              label={t('Audience')}
              description={t(
                'Configure it at the identity provider for adnek as the resource application.',
              )}
              stacked
            >
              <CodeBlock code={saved.id_jag_audience} label={t('Copy audience')} />
            </Row>
          )}
        </Group>
      )}

      <Group title={t('Policy')}>
        <SwitchRow
          id="sso-enabled"
          label={t('Allow sign-in with single sign-on')}
          description={t(
            '“Continue with SSO” on the sign-in page finds this organization by email domain.',
          )}
          checked={form.enabled}
          onChange={(v) => set({ enabled: v, required: v && form.required })}
          disabled={readOnly}
        />
        <SwitchRow
          id="sso-required"
          label={t('Require single sign-on')}
          description={
            verified === 0
              ? t('Verify a domain first.')
              : t(
                  'Members with an email in a verified domain must sign in through the identity provider; their API tokens stop after 7 days without a sign-in. Owners keep their password or passkey.',
                )
          }
          checked={form.required}
          onChange={(v) => set({ required: v })}
          disabled={readOnly || !form.enabled || verified === 0}
        />
        <Row
          label={t('Allowed email domains')}
          htmlFor="sso-domains"
          description={t('Optional, comma-separated. Empty allows every verified domain.')}
        >
          {readOnly ? (
            ro(form.allowed_domains)
          ) : (
            <Input
              id="sso-domains"
              spellCheck={false}
              value={form.allowed_domains}
              onChange={(e) => set({ allowed_domains: e.target.value })}
            />
          )}
        </Row>
        {canEdit && <GroupSaveActions group={group} />}
      </Group>

      {canEdit && conn && (
        <DangerZone title={t('Danger zone')}>
          <Row
            label={t('Remove single sign-on')}
            description={t(
              'Members keep their accounts; those without a password or passkey sign in again after an owner sets one up for them.',
            )}
          >
            <DangerButton onClick={() => setRemoving(true)}>{t('Remove')}</DangerButton>
          </Row>
          <ConfirmDialog
            open={removing}
            onOpenChange={setRemoving}
            title={t('Remove single sign-on?')}
            confirm={t('Remove')}
            onConfirm={async () => {
              await withReauth(() =>
                noContent(api.DELETE('/api/v1/orgs/{org_id}/sso', path(org.id))),
              )
              await qc.invalidateQueries({ queryKey: key(org.id) })
              toast({ title: t('Single sign-on removed'), tone: 'success' })
            }}
          />
        </DangerZone>
      )}
    </FormPage>
  )
}

const day = (iso?: string | null) => (iso ? formatDay(iso.slice(0, 10), 'medium') : '—')

/** The SAML half of "Identity provider": what to register at the IdP, its metadata and the attribute mapping. */
function SAMLRows({
  form,
  set,
  saved,
  readOnly,
  ro,
  onError,
}: {
  form: Form
  set: (p: Partial<Form>) => void
  saved: SSOSettings
  readOnly: boolean
  ro: (v: string) => React.ReactNode
  onError: (msg: string) => void
}) {
  const conn = saved.connection?.type === 'saml' ? saved.connection : undefined
  return (
    <>
      <Row
        label={t('Entity ID (identifier)')}
        description={t('Register both at your identity provider, or give it the SP metadata.')}
        stacked
      >
        <CodeBlock code={saved.saml_entity_id} label={t('Copy entity ID')} />
      </Row>
      <Row label={t('ACS URL (reply URL)')} stacked>
        <CodeBlock code={saved.saml_acs_url} label={t('Copy ACS URL')} />
      </Row>
      <Row
        label={t('SP metadata')}
        description={
          conn
            ? t('The entity ID is also the metadata URL.')
            : t('Available once the SAML connection is saved.')
        }
      >
        {conn && (
          <a
            className={buttonVariants()}
            href={saved.saml_entity_id}
            download="adnek-sp-metadata.xml"
          >
            {t('Download')}
          </a>
        )}
      </Row>
      <Row
        label={t('Identity provider metadata URL')}
        htmlFor="sso-md-url"
        description={t('Fetched again every day, so certificate rollovers need no action.')}
      >
        {readOnly ? (
          ro(form.saml_metadata_url)
        ) : (
          <Input
            id="sso-md-url"
            type="url"
            spellCheck={false}
            value={form.saml_metadata_url}
            onChange={(e) =>
              set({
                saml_metadata_url: e.target.value,
                saml_metadata_xml: '',
                saml_metadata_file: '',
              })
            }
            placeholder="https://"
          />
        )}
      </Row>
      <Row
        label={t('Or upload the metadata file')}
        description={
          form.saml_metadata_file
            ? t('{file} replaces the metadata URL when you save.', {
                file: form.saml_metadata_file,
              })
            : conn && !conn.saml_metadata_url
              ? t(
                  'Uploaded {date}. Upload again when the identity provider changes its certificate.',
                  {
                    date: day(conn.saml_metadata_at),
                  },
                )
              : t('For identity providers without a reachable metadata URL.')
        }
      >
        {!readOnly && (
          <label className={cn(buttonVariants(), 'has-focus-visible:outline-2')}>
            {t('Choose file…')}
            <input
              type="file"
              accept=".xml,application/xml,text/xml"
              className="sr-only"
              onChange={async (e) => {
                const file = e.target.files?.[0]
                if (!file) return
                if (file.size > 1 << 20) {
                  onError(t('The metadata file is larger than 1 MiB.'))
                  return
                }
                set({
                  saml_metadata_xml: await file.text(),
                  saml_metadata_file: file.name,
                  saml_metadata_url: '',
                })
              }}
            />
          </label>
        )}
      </Row>
      {conn && (
        <>
          <Row label={t('Identity provider')} description={conn.saml_sso_url}>
            {ro(conn.issuer)}
          </Row>
          <Row label={t('Signing certificates')}>
            {ro(
              t('{count}, the first expires {date}', {
                count: formatCount(conn.saml_signing_certs),
                date: day(conn.saml_cert_expires),
              }),
            )}
          </Row>
        </>
      )}
      <Row
        label={t('Email attribute')}
        htmlFor="sso-email-attr"
        description={t(
          'Empty: the usual names (emailaddress claim, mail, email). The address must be in a verified domain.',
        )}
      >
        {readOnly ? (
          ro(form.email_attribute)
        ) : (
          <Input
            id="sso-email-attr"
            spellCheck={false}
            value={form.email_attribute}
            onChange={(e) => set({ email_attribute: e.target.value })}
          />
        )}
      </Row>
      <SwitchRow
        id="sso-sign"
        label={t('Sign authentication requests')}
        description={t(
          'Adds a signing certificate to the SP metadata. Turn it on when your identity provider requires signed requests (Keycloak does by default).',
        )}
        checked={form.sign_requests}
        onChange={(v) => set({ sign_requests: v })}
        disabled={readOnly}
      />
    </>
  )
}

const TRUST: Trust[] = ['evidence', 'trust', 'require']

function trustText(v: Trust): [string, string] {
  switch (v) {
    case 'trust':
      return [
        t('The identity provider enforces two-step verification'),
        t(
          'Every sign-in through this connection counts as two-step verification, with or without evidence. Choose it only if your identity provider asks everyone who can reach adnek for a second factor.',
        ),
      ]
    case 'require':
      return [
        t('Require evidence from the identity provider'),
        t(
          'Sign-ins without the identity provider’s confirmation of a second factor are rejected, even where the organization doesn’t require two-step verification.',
        ),
      ]
  }
  return [
    t('Count it when the identity provider confirms it'),
    t(
      'A sign-in counts as two-step verification when the identity provider says a second factor was used. Otherwise members who need two-step verification also set up a passkey or authenticator app in adnek.',
    ),
  ]
}

/** How far the IdP is trusted for two-step verification; bordered radio rows as in the role picker. */
function TrustPicker({
  value,
  onChange,
  disabled,
}: {
  value: Trust
  onChange: (v: Trust) => void
  disabled: boolean
}) {
  return (
    <fieldset className="flex min-w-0 flex-col gap-2">
      <legend className="sr-only">{t('Sign-ins through this connection')}</legend>
      {TRUST.map((v) => {
        const [label, desc] = trustText(v)
        return (
          <label
            key={v}
            className={cn(
              'flex min-h-11 cursor-pointer items-start gap-3 rounded-md border px-3 py-2.5',
              'has-checked:border-primary has-checked:bg-selected has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-ring',
              disabled && 'cursor-not-allowed',
            )}
          >
            <input
              type="radio"
              name="sso-mfa-trust"
              value={v}
              checked={value === v}
              disabled={disabled}
              onChange={() => onChange(v)}
              aria-describedby={`sso-mfa-${v}`}
              className="mt-1 size-4 shrink-0 accent-(--primary) focus-visible:outline-none"
            />
            <span className="flex min-w-0 flex-col">
              <span className="text-body font-medium text-fg">{label}</span>
              <span id={`sso-mfa-${v}`} className="text-callout text-fg-muted">
                {desc}
              </span>
            </span>
          </label>
        )
      })}
    </fieldset>
  )
}

function MappingEditor({
  value,
  onChange,
  readOnly,
}: {
  value: Mapping[]
  onChange: (v: Mapping[]) => void
  readOnly: boolean
}) {
  const update = (i: number, p: Partial<Mapping>) =>
    onChange(value.map((m, j) => (j === i ? { ...m, ...p } : m)))
  if (readOnly && value.length === 0) return <Value>{t('No mappings')}</Value>
  return (
    <div className="flex flex-col gap-2">
      {value.map((m, i) => (
        <div
          // biome-ignore lint/suspicious/noArrayIndexKey: rows have no identity besides their position
          key={i}
          className="grid grid-cols-[minmax(0,1fr)_minmax(7rem,10rem)_2.25rem] items-center gap-2"
        >
          <Input
            aria-label={t('Group')}
            spellCheck={false}
            value={m.group}
            onChange={(e) => update(i, { group: e.target.value })}
            placeholder={t('Group name or ID')}
            disabled={readOnly}
          />
          <Select
            aria-label={t('Role')}
            value={m.role}
            onValueChange={(v) => update(i, { role: v as Role })}
            options={roleOptions()}
            disabled={readOnly}
          />
          {!readOnly && (
            <IconButton
              label={t('Remove mapping')}
              onClick={() => onChange(value.filter((_, j) => j !== i))}
            >
              <X aria-hidden="true" />
            </IconButton>
          )}
        </div>
      ))}
      {!readOnly && (
        <Button
          variant="link"
          className="self-start text-callout"
          onClick={() => onChange([...value, { group: '', role: 'viewer' }])}
        >
          <Plus aria-hidden="true" />
          {t('Add mapping')}
        </Button>
      )}
    </div>
  )
}

function DomainsGroup({
  org,
  domains,
  canEdit,
}: {
  org: number
  domains: Domain[]
  canEdit: boolean
}) {
  const qc = useQueryClient()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState<string>()
  const [error, setError] = useState<string>()
  const refresh = () => qc.invalidateQueries({ queryKey: key(org) })

  async function run(id: string, fn: () => Promise<unknown>, done?: string) {
    setBusy(id)
    setError(undefined)
    try {
      await withReauth(fn)
      await refresh()
      if (done) toast({ title: done, tone: 'success' })
      return true
    } catch (e) {
      setError(errorText(e))
      return false
    } finally {
      setBusy(undefined)
    }
  }

  async function add(e: FormEvent) {
    e.preventDefault()
    if (!name.trim()) return
    const ok = await run('add', () =>
      unwrap(
        api.POST('/api/v1/orgs/{org_id}/domains', { ...path(org), body: { domain: name.trim() } }),
      ),
    )
    if (ok) setName('')
  }

  const dpath = (domain: string) => ({ params: { path: { org_id: org, domain } } })
  return (
    <Group
      title={t('Domains')}
      footer={t(
        'Verified domains let people from your company join by single sign-on and can be required to use it. Verification needs a DNS TXT record.',
      )}
    >
      {error && (
        <div className="px-(--card-p) py-3">
          <Banner tone="danger">{error}</Banner>
        </div>
      )}
      {domains.length === 0 && !canEdit && <Row label={t('No domains yet')} />}
      {domains.map((d) => (
        <Row
          key={d.domain}
          label={d.domain}
          description={d.verified ? t('Verified') : t('Not verified yet')}
          stacked={!d.verified}
        >
          {!d.verified && (
            <div className="flex flex-col gap-2">
              <p className="text-callout text-fg-muted">
                {t('Add this TXT record at your DNS provider, then verify.')}
              </p>
              <CodeBlock
                code={`${d.record_name}  TXT  "${d.record_value}"`}
                label={t('Copy record')}
              />
            </div>
          )}
          {canEdit && (
            <div className="flex gap-2 self-end">
              {!d.verified && (
                <Button
                  loading={busy === `v:${d.domain}`}
                  onClick={() =>
                    void run(
                      `v:${d.domain}`,
                      () =>
                        unwrap(
                          api.POST(
                            '/api/v1/orgs/{org_id}/domains/{domain}/verify',
                            dpath(d.domain),
                          ),
                        ),
                      t('Domain verified'),
                    )
                  }
                >
                  {t('Verify')}
                </Button>
              )}
              <Button
                variant="ghost"
                loading={busy === `d:${d.domain}`}
                onClick={() =>
                  void run(`d:${d.domain}`, () =>
                    noContent(
                      api.DELETE('/api/v1/orgs/{org_id}/domains/{domain}', dpath(d.domain)),
                    ),
                  )
                }
              >
                {t('Remove')}
              </Button>
            </div>
          )}
        </Row>
      ))}
      {canEdit && (
        <form
          onSubmit={add}
          className="flex items-center gap-2 border-t px-(--card-p) py-2 first:border-t-0"
        >
          <Input
            aria-label={t('Domain')}
            placeholder="example.com"
            spellCheck={false}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <Button type="submit" loading={busy === 'add'}>
            {t('Add domain')}
          </Button>
        </form>
      )}
    </Group>
  )
}

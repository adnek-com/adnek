import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { ShowOnce } from '@/components/settings/show-once'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { CheckRow, Field, Input } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { useSites } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { formatDate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { type AgentSignIn, ClientResult, parseJwks, SignInFields } from './agent-client'
import {
  type CreatedToken,
  createServiceAccount,
  createServiceToken,
  errorText,
  holds,
  type Member,
  type MeOrg,
  type Restrictions,
  type RoleInfo,
  type ServiceAccount,
  useMe,
  useMembers,
  usePolicy,
  useRoles,
} from './api'
import { ReauthGate } from './reauth-dialog'
import { RoleSelect } from './role-picker'

// "Connect an agent" (MCP concept §8 use case 3): one service account of kind agent per agent, with a group, a
// supervisor, read-only access to named sites and a lifetime of at most 90 days (or never, chosen by an owner or admin).
// The result shows the MCP URL and the token once, with configuration snippets that read it from ADNEK_TOKEN.

const AGENT_ROLES = ['viewer', 'analyst'] as const
const DAY = 86_400_000

/** What a role (plus the visitor data add-on) grants, from GET /roles. */
function rolePerms(roles: RoleInfo[] | undefined, role: string, visitorData: boolean): string[] {
  const r = roles?.find((x) => x.id === role)
  return r ? [...r.permissions, ...(visitorData ? r.visitor_data_adds : [])] : []
}

/** A supervisor must hold everything the agent's role grants (the API checks the same). */
export function canSupervise(
  roles: RoleInfo[] | undefined,
  m: Pick<Member, 'role' | 'visitor_data' | 'disabled'>,
  agentRole: string,
  agentVisitorData: boolean,
): boolean {
  const held = rolePerms(roles, m.role, m.visitor_data)
  const need = rolePerms(roles, agentRole, agentVisitorData)
  return !m.disabled && need.length > 0 && need.every((p) => holds(held, p))
}

/** Allowed networks as typed: separated by commas or spaces. */
export const splitNetworks = (text: string) => text.split(/[\s,]+/).filter(Boolean)

export type AgentEndpoint = 'readonly' | 'propose'

/** The agent's MCP endpoint on this adnek (same origin as the UI): /mcp/readonly lists only read tools. */
export const mcpUrl = (endpoint: AgentEndpoint, origin = window.location.origin) =>
  `${origin}${endpoint === 'readonly' ? '/mcp/readonly' : '/mcp'}`

/** The token's MCP restrictions (concept §6.3): the endpoint's write mode, denied classes, call budgets. */
export function agentRestrictions(
  endpoint: AgentEndpoint,
  classes: { commerce: boolean; errorText: boolean },
  perMin: string,
  perDay: string,
): Restrictions {
  const deny = [
    ...(classes.commerce ? [] : ['commerce']),
    ...(classes.errorText ? [] : ['error_text']),
  ]
  const n = (v: string) => Math.max(0, Math.trunc(Number(v))) || undefined
  const limits = { per_min: n(perMin), per_day: n(perDay) }
  return {
    write_mode: endpoint === 'readonly' ? 'read' : 'propose',
    ...(deny.length ? { deny_classes: deny } : {}),
    ...(limits.per_min || limits.per_day ? { limits } : {}),
  }
}

/** Copy-paste configuration for the agent: Claude Code, any HTTP MCP client, stdio. The token comes from ADNEK_TOKEN. */
export function agentSnippets(url: string) {
  return {
    claude: `claude mcp add --transport http adnek ${url} \\\n  --header "Authorization: Bearer $ADNEK_TOKEN"`,
    http: JSON.stringify(
      {
        mcpServers: {
          adnek: { url, headers: { Authorization: `Bearer \${ADNEK_TOKEN}` } },
        },
      },
      null,
      2,
    ),
    stdio: JSON.stringify(
      {
        mcpServers: {
          adnek: {
            command: 'docker',
            args: [
              'compose',
              'exec',
              '-T',
              '-e',
              'ADNEK_TOKEN',
              'adnek',
              '/adnek',
              'mcp',
              '--stdio',
            ],
            env: { ADNEK_TOKEN: '<token>' },
          },
        },
      },
      null,
      2,
    ),
  }
}

export function ConnectAgentDialog({
  org,
  onClose,
}: {
  org: MeOrg
  /** `id`: the created agent. */
  onClose: (id?: number) => void
}) {
  const qc = useQueryClient()
  const id = useId()
  const me = useMe().data
  const roles = useRoles()
  const members = useMembers(org.id)
  const policy = usePolicy(org.id)
  const sites = useSites()
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === org.id)

  const [step, setStep] = useState<1 | 2>(1)
  const [form, setForm] = useState(() => ({
    name: '',
    group: '',
    role: 'viewer',
    supervisor: me?.user ? String(me.user.id) : '',
    siteMode: 'selected' as 'all' | 'selected',
    siteIds: [] as number[],
    endpoint: 'readonly' as AgentEndpoint,
    visitorData: false,
    commerce: true,
    errorText: true,
    perMin: '',
    perDay: '',
    cidrs: '',
    lifetime: '90',
    signIn: 'token' as AgentSignIn,
    jwks: '',
  }))
  const set = (patch: Partial<typeof form>) => setForm((f) => ({ ...f, ...patch }))
  const { name, group, role, supervisor, siteMode, siteIds, endpoint, visitorData, commerce } = form
  const { errorText: errorTexts, perMin, perDay, cidrs, lifetime, signIn, jwks } = form
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [sa, setSa] = useState<ServiceAccount>()
  const [token, setToken] = useState<CreatedToken>()

  const eligible = (members.data ?? []).filter((m) =>
    canSupervise(roles.data, m, role, visitorData),
  )
  const ceiling = policy.data?.mcp_scope_ceiling ?? []
  const visitorAllowed = holds(ceiling, 'visits:read')
  // "Never" is for owners and admins, per agent, whatever the org policy on non-expiring service tokens (§12.8).
  const neverAllowed = ['owner', 'admin'].includes(org.role)
  const maxDays = Math.min(90, policy.data?.token_max_days ?? 90)
  const days = [30, 90].filter((d) => d <= maxDays)
  if (!days.includes(maxDays)) days.push(maxDays)

  const errors = {
    name: !name.trim() ? t('Name the agent, e.g. “Weekly digest”.') : undefined,
    supervisor: !eligible.some((m) => String(m.user_id) === supervisor)
      ? t('Choose a member who holds at least the agent’s role.')
      : undefined,
    sites:
      siteMode === 'selected' && siteIds.length === 0
        ? t('Choose at least one website or app.')
        : undefined,
    jwks: signIn === 'private_key_jwt' ? parseJwks(jwks).error : undefined,
  }
  const shown: Partial<typeof errors> = tried ? errors : {}

  function next(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (errors.name || errors.supervisor) return
    setTried(false)
    setStep(2)
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (errors.sites || errors.jwks) return
    setBusy(true)
    setError(undefined)
    try {
      // The account survives a failed token step, so a retry only creates the token.
      const agent =
        sa ??
        (await createServiceAccount(org.id, {
          name: name.trim(),
          kind: 'agent',
          role: role as (typeof AGENT_ROLES)[number],
          visitor_data: visitorData || undefined,
          group: group.trim() || undefined,
          supervisor_user_id: Number(supervisor),
          allowed_cidrs: cidrs.trim() ? splitNetworks(cidrs) : undefined,
        }))
      setSa(agent)
      setToken(
        await createServiceToken(org.id, agent.id, {
          name: name.trim(),
          scopes: visitorData ? ['stats:read', 'visits:read'] : ['stats:read'],
          site_ids: siteMode === 'selected' ? siteIds : undefined,
          restrictions: agentRestrictions(
            endpoint,
            { commerce, errorText: errorTexts },
            perMin,
            perDay,
          ),
          ...(lifetime === 'never'
            ? { never_expires: true }
            : { expires_in_days: Number(lifetime) }),
          ...(signIn === 'token'
            ? {}
            : { oauth_client: signIn === 'private_key_jwt' ? { jwks: parseJwks(jwks).jwks } : {} }),
        }),
      )
      await qc.invalidateQueries({ queryKey: keys.org(org.id) })
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  const toggle = (list: number[], v: number, on: boolean) =>
    on ? [...list, v] : list.filter((x) => x !== v)
  const url = mcpUrl(endpoint)
  const snippets = agentSnippets(url)

  return (
    <Dialog open onOpenChange={(o) => !o && !token && onClose(sa?.id)}>
      <DialogContent size="md" fullScreen hideClose={!!token}>
        <ReauthGate>
          {sa && token?.client_id ? (
            <ClientResult
              created={token}
              mcp={url}
              title={t('Agent connected')}
              step={3}
              stepCount={3}
              onDone={() => onClose(sa.id)}
            />
          ) : sa && token ? (
            <ShowOnce
              title={t('Agent connected')}
              secret={token.token}
              step={3}
              stepCount={3}
              description={
                token.expires_at
                  ? t('“{name}” can read reports until {date}.', {
                      name: sa.name,
                      date: formatDate(token.expires_at),
                    })
                  : t('“{name}” can read reports. Its token never expires.', { name: sa.name })
              }
              usage={t('Store the token as ADNEK_TOKEN where the agent runs, then add adnek:')}
              extra={
                <div className="flex flex-col gap-3">
                  <Field label={t('MCP URL')}>
                    <Input readOnly value={url} className="font-mono" />
                  </Field>
                  <h3 className="text-headline text-fg">{t('Claude Code')}</h3>
                  <CodeBlock code={snippets.claude} />
                  <h3 className="text-headline text-fg">{t('Other MCP clients (HTTP)')}</h3>
                  <CodeBlock code={snippets.http} />
                  <h3 className="text-headline text-fg">{t('Local stdio, on the adnek server')}</h3>
                  <CodeBlock code={snippets.stdio} />
                </div>
              }
              onDone={() => onClose(sa.id)}
            />
          ) : step === 1 ? (
            <form onSubmit={next} noValidate className="flex flex-col gap-5">
              <DialogHeader step={1} stepCount={3}>
                <DialogTitle>{t('Connect an agent')}</DialogTitle>
                <DialogDescription>
                  {t(
                    'An autonomous agent gets its own account in {name}, so you can see and revoke it on its own. It reads reports; it changes nothing.',
                    { name: org.name },
                  )}
                </DialogDescription>
              </DialogHeader>
              <Field label={t('Name')} error={shown.name}>
                <Input
                  value={name}
                  onChange={(e) => set({ name: e.target.value })}
                  maxLength={100}
                  autoComplete="off"
                  autoFocus
                />
              </Field>
              <Field
                label={t('Group')}
                helper={t(
                  'Optional. Agents of one group, e.g. paperclip, are shown and revoked together.',
                )}
              >
                <Input
                  value={group}
                  onChange={(e) => set({ group: e.target.value })}
                  maxLength={50}
                  autoComplete="off"
                />
              </Field>
              <RoleSelect
                roles={roles.data}
                options={AGENT_ROLES}
                value={role}
                onChange={(role) => set({ role })}
                actorPerms={org.permissions}
                label={t('Role')}
              />
              <Field
                label={t('Supervisor')}
                error={shown.supervisor}
                helper={t('Answers for the agent. Only members who hold at least its role.')}
              >
                <Select
                  value={supervisor}
                  onValueChange={(supervisor) => set({ supervisor })}
                  placeholder={t('Choose a member')}
                  options={eligible.map((m) => ({
                    value: String(m.user_id),
                    label: m.name ? `${m.name} (${m.email})` : m.email,
                  }))}
                />
              </Field>
              <DialogFooter>
                <Button onClick={() => onClose()}>{t('Cancel')}</Button>
                <Button type="submit" variant="primary">
                  {t('Continue')}
                </Button>
              </DialogFooter>
            </form>
          ) : (
            <form onSubmit={submit} noValidate className="flex flex-col gap-5">
              <DialogHeader step={2} stepCount={3}>
                <DialogTitle>{t('What {name} may read', { name: name.trim() })}</DialogTitle>
                <DialogDescription>
                  {t(
                    'Read-only: reports of the websites and apps you choose. Revoke it any time under AI access.',
                  )}
                </DialogDescription>
              </DialogHeader>
              {error && <Banner tone="danger">{error}</Banner>}
              <Field
                label={t('Endpoint')}
                helper={
                  endpoint === 'readonly'
                    ? t(
                        '/mcp/readonly lists only read tools, whatever the token allows. Recommended.',
                      )
                    : t(
                        '/mcp with changes as proposals. The token reads only, so it proposes nothing until it gets more access.',
                      )
                }
              >
                <Select
                  value={endpoint}
                  onValueChange={(v) => set({ endpoint: v as AgentEndpoint })}
                  options={[
                    { value: 'readonly', label: t('Read only (/mcp/readonly)') },
                    { value: 'propose', label: t('Read and propose changes (/mcp)') },
                  ]}
                />
              </Field>
              <fieldset className="flex flex-col gap-2">
                <legend className="mb-2 text-headline text-fg">{t('Websites and apps')}</legend>
                <SegmentedControl
                  label={t('Websites and apps')}
                  value={siteMode}
                  onValueChange={(siteMode) => set({ siteMode })}
                  options={[
                    { value: 'selected', label: t('Selected websites and apps') },
                    { value: 'all', label: t('All websites and apps') },
                  ]}
                />
                {siteMode === 'selected' && (
                  <div aria-describedby={shown.sites ? `${id}-sites-err` : undefined}>
                    {orgSites.map((s) => (
                      <CheckRow
                        key={s.id}
                        id={`${id}-site-${s.id}`}
                        label={s.name}
                        description={s.domain}
                        checked={siteIds.includes(s.id)}
                        onChange={(on) => set({ siteIds: toggle(siteIds, s.id, on) })}
                      />
                    ))}
                    {shown.sites && (
                      <p id={`${id}-sites-err`} role="alert" className="text-callout text-danger">
                        {shown.sites}
                      </p>
                    )}
                  </div>
                )}
              </fieldset>
              <CheckRow
                id={`${id}-visitor`}
                label={t('Visitor-level data')}
                description={
                  visitorAllowed
                    ? t(
                        'Single visits and visitor profiles. Off by default: they are personal data and leave adnek with every answer.',
                      )
                    : t('Blocked by the organization’s MCP policy.')
                }
                checked={visitorData}
                disabled={!visitorAllowed || !!sa}
                onChange={(visitorData) => set({ visitorData })}
              />
              <CheckRow
                id={`${id}-commerce`}
                label={t('Commerce data')}
                description={t('Orders, revenue and subscriptions.')}
                checked={commerce}
                onChange={(commerce) => set({ commerce })}
              />
              <CheckRow
                id={`${id}-errors`}
                label={t('Error texts')}
                description={t(
                  'Error messages and stack traces, which can contain text from visitors.',
                )}
                checked={errorTexts}
                onChange={(errorText) => set({ errorText })}
              />
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label={t('Calls per minute')}>
                  <Input
                    type="number"
                    min={0}
                    inputMode="numeric"
                    value={perMin}
                    placeholder={t('No limit')}
                    onChange={(e) => set({ perMin: e.target.value })}
                  />
                </Field>
                <Field label={t('Calls per day')}>
                  <Input
                    type="number"
                    min={0}
                    inputMode="numeric"
                    value={perDay}
                    placeholder={t('No limit')}
                    onChange={(e) => set({ perDay: e.target.value })}
                  />
                </Field>
              </div>
              <SignInFields
                value={signIn}
                onChange={(signIn) => set({ signIn })}
                jwks={jwks}
                onJwks={(jwks) => set({ jwks })}
                error={shown.jwks}
              />
              <Field
                label={t('Allowed networks')}
                helper={t(
                  'Optional. The token works only from these addresses, e.g. 203.0.113.0/24, separated by commas.',
                )}
              >
                <Input
                  value={cidrs}
                  onChange={(e) => set({ cidrs: e.target.value })}
                  autoComplete="off"
                  disabled={!!sa}
                />
              </Field>
              <Field
                label={t('Lifetime')}
                helper={
                  lifetime === 'never'
                    ? undefined
                    : t('Until {date}. Connect it again before then.', {
                        date: formatDate(
                          new Date(Date.now() + Number(lifetime) * DAY).toISOString(),
                        ),
                      })
                }
              >
                <Select
                  value={lifetime}
                  onValueChange={(lifetime) => set({ lifetime })}
                  options={[
                    ...days.map((d) => ({
                      value: String(d),
                      label: t('{count} days', { count: d }),
                    })),
                    ...(neverAllowed ? [{ value: 'never', label: t('Never expires') }] : []),
                  ]}
                />
              </Field>
              {lifetime === 'never' && (
                <Banner tone="warning">
                  {t(
                    'A token that never expires works until someone revokes it. AI access marks the agent with a warning for as long as it exists; allowed networks are recommended.',
                  )}
                </Banner>
              )}
              <DialogFooter>
                <Button onClick={() => (sa ? onClose(sa.id) : setStep(1))}>
                  {sa ? t('Cancel') : t('Back')}
                </Button>
                <Button type="submit" variant="primary" loading={busy}>
                  {t('Connect agent')}
                </Button>
              </DialogFooter>
            </form>
          )}
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

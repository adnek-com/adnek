import { useQueryClient } from '@tanstack/react-query'
import { AlertTriangle } from 'lucide-react'
import { type FormEvent, useState } from 'react'
import {
  Aside,
  DangerButton,
  DangerZone,
  FactList,
  FormPage,
  Group,
  NoAccess,
  Row,
  Section,
} from '@/components/settings/page'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { RelTime } from '@/components/ui/rel-time'
import { Select } from '@/components/ui/select'
import { useOrgApprovals } from '@/features/approvals/api'
import { ApprovalTable } from '@/features/approvals/approvals'
import { keys } from '@/lib/api/keys'
import { t } from '@/lib/i18n'
import { RotateClientDialog } from './agent-client'
import { ConnectAgentDialog, canSupervise, splitNetworks } from './agent-wizard'
import {
  type AuditFilters,
  type EmbedProfile,
  errorText,
  holds,
  type MeOrg,
  type OAuthGrant,
  type Restrictions,
  revokeAllAIAccess,
  revokeOrgOAuthGrant,
  revokeServiceToken,
  roleLabel,
  type ServiceAccount,
  setMyOAuthGrantRestrictions,
  setServiceTokenRestrictions,
  setWriteWithoutConfirmation,
  type Token,
  updateEmbedProfile,
  updateServiceAccount,
  useAuditEvents,
  useCurrentOrg,
  useEmbedProfiles,
  useMe,
  useMembers,
  useOrgOAuthGrants,
  useOrgTokens,
  usePolicy,
  useRoles,
  useServiceAccounts,
} from './api'
import { actorName, eventLabel, Outcome } from './audit'
import { EMBED_TOOLS, EmbedProfileDialog } from './embed-profile-dialog'
import { ReauthGate } from './reauth-dialog'
import { McpRestrictionsFields, restricted, scopeSummary } from './tokens'
import { Expiry, useSiteText } from './you-common'

// Settings › AI access (MCP concept §6.8): every OAuth connection of the organization, its agents and what they did
// (the audit log filtered by credential), with Revoke and Revoke all. Owners and admins (tokens:manage).

interface Agent extends ServiceAccount {
  tokens: Token[]
  never: boolean
  lastUsed: string | null
  expires: string | null
}

/** The latest of some ISO times, or null. */
const latest = (list: (string | null | undefined)[]) =>
  list.reduce<string | null>((max, v) => (v && (!max || v > max) ? v : max), null)

/** The permanent mark of an agent whose token never expires (owner decision §12.8). */
function NeverBadge() {
  return (
    <Badge variant="warning">
      <AlertTriangle aria-hidden="true" />
      {t('Never expires')}
    </Badge>
  )
}

type Feed = { label: string; filters: AuditFilters }

/** One credential whose restrictions the dialog saves: an agent token or one of your OAuth connections. */
interface Target {
  label: string
  value: Restrictions
  save: (r: Restrictions) => Promise<unknown>
}

interface Editing {
  name: string
  targets: Target[]
}

/** Restrictions in a canonical form, so equal sets compare equal whatever the order or empty fields. */
const restrictionsKey = (r?: Restrictions) =>
  JSON.stringify([
    [...(r?.toolsets ?? [])].sort(),
    [...(r?.deny_classes ?? [])].sort(),
    r?.write_mode ?? '',
    r?.max_range_days ?? 0,
    r?.limits?.per_min ?? 0,
    r?.limits?.per_day ?? 0,
    r?.limits?.writes_per_hour ?? 0,
    r?.limits?.read_bytes_per_day ?? 0,
  ])

/**
 * Edit the MCP restrictions of an agent's tokens or of one of your connected apps (fresh sign-in for tokens). Tokens
 * that share their restrictions are edited together; a partial failure names the tokens not saved and retries only
 * those. Tokens with different restrictions are edited one at a time, so no setting is overwritten unseen.
 */
function RestrictionsDialog({
  editing,
  onClose,
}: {
  editing: Editing
  onClose: (saved: boolean) => void
}) {
  const { targets } = editing
  const differ = targets.some(
    (x) => restrictionsKey(x.value) !== restrictionsKey(targets[0]?.value),
  )
  const [pick, setPick] = useState(0)
  const [value, setValue] = useState<Restrictions>(targets[0]?.value ?? {})
  // The tokens a save missed, with the value they missed; retrying that value saves only them.
  const [failed, setFailed] = useState<{ targets: Target[]; value: Restrictions }>()
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const retry = !differ && failed?.value === value
  async function save(e: FormEvent) {
    e.preventDefault()
    const todo = differ ? targets.slice(pick, pick + 1) : retry ? failed.targets : targets
    setBusy(true)
    setError(undefined)
    const results = await Promise.allSettled(todo.map((x) => x.save(value)))
    setBusy(false)
    const bad = todo.filter((_, i) => results[i]?.status === 'rejected')
    if (!bad.length) return onClose(true)
    const reason = results.find((r) => r.status === 'rejected')?.reason
    if (bad.length < todo.length) setSaved(true)
    setFailed({ targets: bad, value })
    setError(
      targets.length > 1
        ? t('Not saved for {tokens}: {error}', {
            tokens: bad.map((x) => x.label).join(', '),
            error: errorText(reason),
          })
        : errorText(reason),
    )
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose(saved)}>
      <DialogContent size="md">
        <ReauthGate>
          <form onSubmit={save} noValidate className="flex flex-col gap-5">
            <DialogHeader>
              <DialogTitle>{t('MCP restrictions of {name}', { name: editing.name })}</DialogTitle>
              <DialogDescription>
                {t('They apply from the next request and are recorded in the audit log.')}
              </DialogDescription>
            </DialogHeader>
            {differ && (
              <>
                <Banner tone="warning">
                  {t('Its tokens have different restrictions, so you edit one token at a time.')}
                </Banner>
                <Field label={t('Token')}>
                  <Select
                    value={String(pick)}
                    onValueChange={(v) => {
                      setPick(Number(v))
                      setValue(targets[Number(v)]?.value ?? {})
                      setError(undefined)
                    }}
                    options={targets.map((x, i) => ({ value: String(i), label: x.label }))}
                  />
                </Field>
              </>
            )}
            {error && <Banner tone="danger">{error}</Banner>}
            <McpRestrictionsFields value={value} onChange={setValue} open />
            <DialogFooter>
              <Button onClick={() => onClose(saved)}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {retry ? t('Try again') : t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

/** Edit an agent's group, supervisor and allowed networks; assigning a supervisor lifts a suspension. */
function AgentDialog({
  org,
  agent,
  onClose,
}: {
  org: MeOrg
  agent: Agent
  onClose: (saved: boolean) => void
}) {
  const roles = useRoles()
  const members = useMembers(org.id)
  const [group, setGroup] = useState(agent.group)
  const [supervisor, setSupervisor] = useState(
    agent.unsupervised || !agent.supervisor_user_id ? '' : String(agent.supervisor_user_id),
  )
  const [cidrs, setCidrs] = useState((agent.allowed_cidrs ?? []).join(', '))
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const eligible = (members.data ?? []).filter((m) =>
    canSupervise(roles.data, m, agent.role, agent.visitor_data),
  )
  const supervisorError = !eligible.some((m) => String(m.user_id) === supervisor)
    ? t('Choose a member who holds at least the agent’s role.')
    : undefined
  async function save(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (supervisorError) return
    setBusy(true)
    setError(undefined)
    try {
      await updateServiceAccount(org.id, agent.id, {
        group: group.trim(),
        supervisor_user_id: Number(supervisor),
        allowed_cidrs: splitNetworks(cidrs),
      })
      onClose(true)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose(false)}>
      <DialogContent size="md">
        <ReauthGate>
          <form onSubmit={save} noValidate className="flex flex-col gap-5">
            <DialogHeader>
              <DialogTitle>
                {agent.unsupervised
                  ? t('Assign a supervisor to {name}', { name: agent.name })
                  : t('Edit {name}', { name: agent.name })}
              </DialogTitle>
              <DialogDescription>
                {t(
                  'Changes apply from the agent’s next request and are recorded in the audit log.',
                )}
              </DialogDescription>
            </DialogHeader>
            {agent.unsupervised && (
              <Banner tone="warning">
                {t(
                  'Suspended: its supervisor left the organization, is disabled or no longer holds its role. Its tokens are refused until you assign a supervisor.',
                )}
              </Banner>
            )}
            {error && <Banner tone="danger">{error}</Banner>}
            <Field
              label={t('Supervisor')}
              error={tried ? supervisorError : undefined}
              helper={t('Answers for the agent. Only members who hold at least its role.')}
            >
              <Select
                value={supervisor}
                onValueChange={setSupervisor}
                placeholder={t('Choose a member')}
                options={eligible.map((m) => ({
                  value: String(m.user_id),
                  label: m.name ? `${m.name} (${m.email})` : m.email,
                }))}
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
                onChange={(e) => setGroup(e.target.value)}
                maxLength={50}
                autoComplete="off"
              />
            </Field>
            <Field
              label={t('Allowed networks')}
              helper={t(
                'Optional. Its tokens work only from these addresses, e.g. 203.0.113.0/24, separated by commas. Empty: any network.',
              )}
            >
              <Input value={cidrs} onChange={(e) => setCidrs(e.target.value)} autoComplete="off" />
            </Field>
            <DialogFooter>
              <Button onClick={() => onClose(false)}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

export function AiAccessPane() {
  const org = useCurrentOrg()
  const me = useMe()
  const qc = useQueryClient()
  const perms = org?.permissions ?? []
  const can = holds(perms, 'tokens:manage') && holds(perms, 'service_accounts:manage')
  const grants = useOrgOAuthGrants(org?.id, can)
  const sas = useServiceAccounts(org?.id, can)
  const tokens = useOrgTokens(org?.id, can)
  const members = useMembers(can ? org?.id : undefined)
  const policy = usePolicy(can ? org?.id : undefined)
  const approvals = useOrgApprovals(org?.id, can)
  const siteText = useSiteText()
  const allFeed: Feed = { label: t('All AI tool calls'), filters: { days: 30, action: 'mcp.' } }
  const [feed, setFeed] = useState<Feed>(allFeed)
  const events = useAuditEvents(org?.id, feed.filters, can && holds(perms, 'audit:read'))
  const [connecting, setConnecting] = useState(false)
  const [disconnect, setDisconnect] = useState<OAuthGrant>()
  const [revokeAgent, setRevokeAgent] = useState<Agent>()
  const [revokeAll, setRevokeAll] = useState(false)
  const [editing, setEditing] = useState<Editing>()
  const [editAgent, setEditAgent] = useState<Agent>()
  const [confirmMode, setConfirmMode] = useState<Agent>()
  const [rotate, setRotate] = useState<{ agent: Agent; client: Token }>()
  const owner = holds(perms, 'security:manage')
  const canEmbed = can && holds(perms, 'ai:configure')
  const profiles = useEmbedProfiles(org?.id, canEmbed)
  // undefined: closed; null: a new profile.
  const [editProfile, setEditProfile] = useState<EmbedProfile | null>()
  const [toggleProfile, setToggleProfile] = useState<EmbedProfile>()

  if (!org || !can)
    return (
      <FormPage title={t('AI access')}>
        <NoAccess
          pane={t('AI access')}
          reason={
            me.data?.credential_type === 'session'
              ? t('the owner or admin role')
              : t('a browser sign-in')
          }
          signIn={me.data?.credential_type !== 'session'}
        />
      </FormPage>
    )

  const memberName = (id?: number) => {
    const m = members.data?.find((x) => x.user_id === id)
    return m ? m.name || m.email : undefined
  }
  const agents: Agent[] = (sas.data ?? [])
    .filter((s) => s.kind === 'agent')
    .map((s) => {
      const own = (tokens.data ?? []).filter((x) => x.service_account_id === s.id)
      return {
        ...s,
        tokens: own,
        never: own.some((x) => !x.expires_at),
        lastUsed: latest(own.map((x) => x.last_used_at)),
        expires: latest(own.map((x) => x.expires_at)),
      }
    })
  const show = (label: string, filters: Omit<AuditFilters, 'days'>) => {
    setFeed({ label, filters: { days: 30, ...filters } })
    document.getElementById('ai-activity')?.scrollIntoView({ block: 'start' })
  }
  const refresh = () => qc.invalidateQueries({ queryKey: keys.org(org.id) })

  const grantColumns: DataTableColumn<OAuthGrant>[] = [
    {
      id: 'app',
      header: t('App'),
      kind: 'dimension',
      value: (g) => g.client_name,
      title: (g) => g.client_name,
      render: (g) => (
        <>
          <span className="flex min-w-0 items-center gap-2 font-medium">
            <span className="truncate">{g.client_name}</span>
            {restricted(g.restrictions) && <Badge>{t('MCP restricted')}</Badge>}
          </span>
          <span className="text-callout text-fg-muted">
            {g.registration === 'dcr' ? (
              <Badge variant="warning">{t('Unverified app')}</Badge>
            ) : (
              g.client_host
            )}
          </span>
        </>
      ),
    },
    {
      id: 'person',
      header: t('Person'),
      kind: 'metric',
      className: 'w-40 text-left font-normal text-fg',
      value: (g) => g.user_name || g.user_email || '',
    },
    {
      id: 'access',
      header: t('Access'),
      kind: 'metric',
      sortable: false,
      className: 'w-48 text-left font-normal text-fg max-lg:hidden',
      value: (g) => scopeSummary(g.scopes),
      render: (g) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{scopeSummary(g.scopes)}</span>
          <span className="truncate text-callout text-fg-muted">
            {siteText(g.site_ids, t('All their websites and apps'))}
          </span>
        </span>
      ),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      className: 'w-28 text-left font-normal text-fg',
      value: (g) => g.last_used_at ?? '',
      render: (g) => <RelTime iso={g.last_used_at} />,
    },
  ]

  const agentColumns: DataTableColumn<Agent>[] = [
    {
      id: 'agent',
      header: t('Agent'),
      kind: 'dimension',
      value: (a) => a.name.toLowerCase(),
      title: (a) => a.name,
      render: (a) => (
        <>
          <span className="flex min-w-0 items-center gap-2 font-medium">
            <span className="truncate">{a.name}</span>
            {a.disabled && <Badge>{t('Disabled')}</Badge>}
            {a.tokens.some((x) => restricted(x.restrictions)) && (
              <Badge>{t('MCP restricted')}</Badge>
            )}
            {a.write_without_confirmation && (
              <Badge variant="warning">{t('Skips confirmations')}</Badge>
            )}
            {a.tokens.some((x) => x.oauth_client_id) && <Badge>{t('OAuth client')}</Badge>}
          </span>
          <span className="text-callout text-fg-muted">
            {a.group
              ? t('Group {group} · {role}', { group: a.group, role: roleLabel(a.role) })
              : roleLabel(a.role)}
          </span>
        </>
      ),
    },
    {
      id: 'supervisor',
      header: t('Supervisor'),
      kind: 'metric',
      className: 'w-40 text-left font-normal text-fg',
      value: (a) => (a.unsupervised ? '' : (memberName(a.supervisor_user_id) ?? '')),
      render: (a) =>
        a.unsupervised ? (
          <Badge variant="warning">{t('Suspended – no supervisor')}</Badge>
        ) : (
          memberName(a.supervisor_user_id)
        ),
    },
    {
      id: 'lifetime',
      header: t('Expires'),
      kind: 'metric',
      className: 'w-36 text-left font-normal text-fg',
      value: (a) => (a.never ? '~' : (a.expires ?? '')),
      render: (a) =>
        a.never ? (
          <NeverBadge />
        ) : a.expires ? (
          <Expiry iso={a.expires} />
        ) : (
          <span className="text-fg-muted">{t('No token')}</span>
        ),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      className: 'w-28 text-left font-normal text-fg',
      value: (a) => a.lastUsed ?? '',
      render: (a) => <RelTime iso={a.lastUsed} />,
    },
  ]

  const toolsText = (tools: string[]) =>
    tools.length === EMBED_TOOLS.length
      ? t('All tools')
      : EMBED_TOOLS.filter((x) => tools.includes(x.tool))
          .map((x) => x.label)
          .join(', ')
  const profileColumns: DataTableColumn<EmbedProfile>[] = [
    {
      id: 'profile',
      header: t('Profile'),
      kind: 'dimension',
      value: (p) => p.name.toLowerCase(),
      title: (p) => p.name,
      render: (p) => (
        <>
          <span className="flex min-w-0 items-center gap-2 font-medium">
            <span className="truncate">{p.name}</span>
            {!p.enabled && <Badge>{t('Disabled')}</Badge>}
          </span>
          <code className="truncate font-mono text-callout text-fg-muted">
            {p.filter_dimension}
          </code>
        </>
      ),
    },
    {
      id: 'access',
      header: t('Access'),
      kind: 'metric',
      sortable: false,
      className: 'w-48 text-left font-normal text-fg max-lg:hidden',
      value: (p) => siteText(p.site_ids),
      render: (p) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{siteText(p.site_ids)}</span>
          <span className="truncate text-callout text-fg-muted">
            {[toolsText(p.tools), p.classes.includes('commerce') && t('Commerce data')]
              .filter(Boolean)
              .join(' · ')}
          </span>
        </span>
      ),
    },
    {
      id: 'tokens',
      header: t('Tokens'),
      kind: 'metric',
      sortable: false,
      className: 'w-40 text-left font-normal text-fg',
      value: (p) => p.ttl_minutes,
      render: (p) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{t('{count} minutes', { count: p.ttl_minutes })}</span>
          <span className="truncate text-callout text-fg-muted">
            {t('{count} calls/min per user', { count: p.quota_per_min })}
          </span>
        </span>
      ),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      className: 'w-28 text-left font-normal text-fg',
      value: (p) => p.last_used_at ?? '',
      render: (p) => <RelTime iso={p.last_used_at} />,
    },
  ]

  const evs = events.data?.pages.flatMap((p) => p.events) ?? []
  const ceiling = policy.data?.mcp_scope_ceiling ?? []

  return (
    <FormPage
      title={t('AI access')}
      lede={t(
        'AI clients and agents that can read {name} over MCP, and what they did. Revoking takes effect on their next request.',
        { name: org.name },
      )}
      actions={
        <>
          {canEmbed && (
            <Button onClick={() => setEditProfile(null)}>{t('New embed profile')}</Button>
          )}
          <Button variant="primary" onClick={() => setConnecting(true)}>
            {t('Connect an agent')}
          </Button>
        </>
      }
      aside={
        <Aside title={t('Organization policy')}>
          <FactList
            facts={[
              {
                label: t('MCP connections'),
                value: policy.data?.mcp_enabled === false ? t('Off') : t('Allowed'),
              },
              {
                label: t('Visitor data over MCP'),
                value: holds(ceiling, 'visits:read') ? t('Allowed') : t('Blocked'),
              },
            ]}
          />
          <p className="text-callout text-fg-muted">
            {t('Owners change both under Security › Security policies.')}
          </p>
        </Aside>
      }
    >
      <Group
        title={t('Open approvals')}
        footer={t(
          'Changes and proposals from AI clients and agents that wait for a person: the one who connected the app, or the agent’s supervisor or an owner.',
        )}
      >
        <ApprovalTable
          caption={t('Open approvals of the organization')}
          rows={approvals.data ?? []}
          loading={approvals.isPending}
          error={approvals.isError ? errorText(approvals.error) : undefined}
          onRetry={() => void approvals.refetch()}
          empty={<EmptyState title={t('No open approvals')} />}
        />
      </Group>

      <Group title={t('Connected apps')}>
        <DataTable
          caption={t('Connected apps of the organization')}
          columns={grantColumns}
          rows={grants.data ?? []}
          rowId={(g) => `grant-${g.id}`}
          rowHeight="double"
          loading={grants.isPending}
          loadingRows={2}
          error={grants.isError ? errorText(grants.error) : undefined}
          onRetry={() => void grants.refetch()}
          rowActions={(g) => [
            {
              label: t('Show activity'),
              onSelect: () => show(g.client_name, { grantId: g.id }),
            },
            // Only your own connections: the API changes a grant for the person who granted it.
            ...(g.user_id === me.data?.user?.id
              ? [
                  {
                    label: t('Edit restrictions…'),
                    onSelect: () =>
                      setEditing({
                        name: g.client_name,
                        targets: [
                          {
                            label: g.client_name,
                            value: g.restrictions,
                            save: (r) => setMyOAuthGrantRestrictions(g.id, r),
                          },
                        ],
                      }),
                  },
                ]
              : []),
            { label: t('Disconnect…'), destructive: true, onSelect: setDisconnect },
          ]}
          listRow={{
            secondary: (g) => g.user_name || g.user_email || '',
            trailing: (g) => <RelTime iso={g.last_used_at} />,
          }}
          empty={
            <EmptyState title={t('No connected apps')}>
              {t('When a member connects an MCP client like Claude, it appears here.')}
            </EmptyState>
          }
        />
      </Group>

      <Group
        title={t('Agents')}
        footer={t(
          'Agents are service accounts of kind agent. Rename or delete them under Members › Service accounts.',
        )}
      >
        <DataTable
          caption={t('Agents of the organization')}
          columns={agentColumns}
          rows={agents}
          rowId={(a) => `agent-${a.id}`}
          rowHeight="double"
          loading={sas.isPending || tokens.isPending}
          loadingRows={2}
          error={sas.isError ? errorText(sas.error) : undefined}
          onRetry={() => void sas.refetch()}
          rowActions={(a) => [
            {
              label: t('Show activity'),
              onSelect: () => show(a.name, { serviceAccountId: a.id }),
            },
            {
              label: a.unsupervised ? t('Assign a supervisor…') : t('Edit…'),
              onSelect: setEditAgent,
            },
            ...(a.tokens.length
              ? [
                  {
                    label: t('Edit restrictions…'),
                    onSelect: () =>
                      setEditing({
                        name: a.name,
                        targets: a.tokens.map((tok) => ({
                          label: `${tok.name} (${tok.display})`,
                          value: tok.restrictions ?? {},
                          save: (r) => setServiceTokenRestrictions(org.id, a.id, tok.id, r),
                        })),
                      }),
                  },
                  // Agents' OAuth clients (client credentials): a new secret or new public keys.
                  ...a.tokens
                    .filter((tok) => tok.oauth_client_id)
                    .map((tok) => ({
                      label: t('Rotate credential of {name}…', { name: tok.name }),
                      onSelect: () => setRotate({ agent: a, client: tok }),
                    })),
                  { label: t('Revoke…'), destructive: true, onSelect: setRevokeAgent },
                ]
              : []),
            // Owners only (security:manage), with a fresh sign-in; audited.
            ...(owner
              ? [
                  {
                    label: a.write_without_confirmation
                      ? t('Require confirmations…')
                      : t('Skip confirmations…'),
                    onSelect: setConfirmMode,
                  },
                ]
              : []),
          ]}
          listRow={{
            secondary: (a) =>
              a.unsupervised
                ? t('Suspended – no supervisor')
                : (memberName(a.supervisor_user_id) ?? ''),
            trailing: (a) => (a.never ? <NeverBadge /> : <RelTime iso={a.lastUsed} />),
          }}
          empty={
            <EmptyState title={t('No agents yet')}>
              {t('Connect one per agent, so you can see and revoke each on its own.')}
            </EmptyState>
          }
        />
      </Group>

      {canEmbed && (
        <Group
          title={t('Embed profiles')}
          footer={t(
            'Your app’s backend mints the tokens with a service token that holds “Mint embed tokens”.',
          )}
        >
          <DataTable
            caption={t('Embed profiles of the organization')}
            columns={profileColumns}
            rows={profiles.data ?? []}
            rowId={(p) => `embed-${p.id}`}
            rowHeight="double"
            loading={profiles.isPending}
            loadingRows={2}
            error={profiles.isError ? errorText(profiles.error) : undefined}
            onRetry={() => void profiles.refetch()}
            rowActions={(p) => [
              { label: t('Edit…'), onSelect: setEditProfile },
              p.enabled
                ? { label: t('Disable…'), destructive: true, onSelect: setToggleProfile }
                : { label: t('Enable…'), onSelect: setToggleProfile },
            ]}
            listRow={{
              secondary: (p) => siteText(p.site_ids),
              trailing: (p) => <RelTime iso={p.last_used_at} />,
            }}
            empty={
              <EmptyState title={t('No embed profiles yet')}>
                {t(
                  'A profile lets your app’s backend mint short-lived tokens, so each of your users can ask AI about their own data only.',
                )}
              </EmptyState>
            }
          />
        </Group>
      )}

      {holds(perms, 'audit:read') && (
        <Section
          id="ai-activity"
          title={t('Activity: {label}', { label: feed.label })}
          actions={
            feed.filters.action !== 'mcp.' && (
              <Button size="sm" onClick={() => setFeed(allFeed)}>
                {t('Show all AI tool calls')}
              </Button>
            )
          }
          footnote={t('The last 30 days of the audit log.')}
        >
          <Card clip>
            {events.isError ? (
              <EmptyState title={t('The activity couldn’t load')}>
                {errorText(events.error)}
              </EmptyState>
            ) : !events.isPending && evs.length === 0 ? (
              <EmptyState title={t('No activity in the last 30 days')} />
            ) : (
              <ul className="divide-y">
                {evs.map((e) => (
                  <li
                    key={e.id}
                    className="flex min-h-11 items-center gap-3 px-(--card-p) py-2 text-callout"
                  >
                    <span className="w-24 shrink-0 text-fg-muted">
                      <RelTime iso={e.occurred_at} />
                    </span>
                    <span className="min-w-0 flex-1 truncate text-fg">
                      {eventLabel(e)}
                      {e.target_type === 'mcp_tool' && (
                        <code className="ml-2 font-mono text-fg-muted">{e.target_id}</code>
                      )}
                    </span>
                    <span className="w-40 shrink-0 truncate text-fg-muted max-md:hidden">
                      {actorName(e)}
                    </span>
                    <Outcome outcome={e.outcome} />
                  </li>
                ))}
              </ul>
            )}
          </Card>
          {events.hasNextPage && (
            <Button
              className="mt-2"
              loading={events.isFetchingNextPage}
              onClick={() => void events.fetchNextPage()}
            >
              {t('Load more')}
            </Button>
          )}
        </Section>
      )}

      <DangerZone>
        <Row
          label={t('Revoke all AI access')}
          description={t(
            'Disconnects every MCP app and revokes every agent token. The agents stay and can get new tokens.',
          )}
        >
          <DangerButton onClick={() => setRevokeAll(true)}>{t('Revoke all…')}</DangerButton>
        </Row>
      </DangerZone>

      {connecting && (
        <ConnectAgentDialog
          org={org}
          onClose={() => {
            setConnecting(false)
            void refresh()
          }}
        />
      )}
      {editAgent && (
        <AgentDialog
          org={org}
          agent={editAgent}
          onClose={async (saved) => {
            setEditAgent(undefined)
            if (saved) await refresh()
          }}
        />
      )}
      {rotate && (
        <RotateClientDialog
          org={org}
          agentId={rotate.agent.id}
          agentName={rotate.agent.name}
          client={rotate.client}
          onClose={async (saved) => {
            setRotate(undefined)
            if (saved) await refresh()
          }}
        />
      )}
      {editProfile !== undefined && (
        <EmbedProfileDialog
          org={org}
          profile={editProfile ?? undefined}
          onClose={async (saved) => {
            setEditProfile(undefined)
            if (saved) await refresh()
          }}
        />
      )}
      <ConfirmDialog
        open={!!toggleProfile}
        onOpenChange={(o) => !o && setToggleProfile(undefined)}
        danger={toggleProfile?.enabled}
        title={
          toggleProfile?.enabled
            ? t('Disable {name}?', { name: toggleProfile.name })
            : t('Enable {name}?', { name: toggleProfile?.name })
        }
        description={
          toggleProfile?.enabled
            ? t(
                'Your backend can’t mint tokens with it any more, and its tokens stop working on their next call. You can enable it again.',
              )
            : t('Your backend can mint tokens with it again. You’ll confirm it’s you first.')
        }
        confirm={toggleProfile?.enabled ? t('Disable') : t('Enable')}
        onConfirm={async () => {
          if (!toggleProfile) return
          await updateEmbedProfile(org.id, toggleProfile.id, { enabled: !toggleProfile.enabled })
          await refresh()
        }}
      />
      {editing && (
        <RestrictionsDialog
          editing={editing}
          onClose={async (saved) => {
            setEditing(undefined)
            if (saved) await refresh()
          }}
        />
      )}
      <ConfirmDialog
        open={!!disconnect}
        onOpenChange={(o) => !o && setDisconnect(undefined)}
        title={t('Disconnect {client_name}?', { client_name: disconnect?.client_name })}
        description={t('{name} will need to approve it again to use {org_name}.', {
          name: disconnect ? disconnect.user_name || disconnect.user_email || '' : '',
          org_name: org.name,
        })}
        confirm={t('Disconnect')}
        onConfirm={async () => {
          if (!disconnect) return
          await revokeOrgOAuthGrant(org.id, disconnect.id)
          await refresh()
        }}
      />
      <ConfirmDialog
        open={!!revokeAgent}
        onOpenChange={(o) => !o && setRevokeAgent(undefined)}
        title={t('Revoke {name}’s access?', { name: revokeAgent?.name })}
        description={t(
          'Its tokens stop working on the next request. The agent stays; connect it again with a new token.',
        )}
        confirm={t('Revoke')}
        onConfirm={async () => {
          if (!revokeAgent) return
          for (const tok of revokeAgent.tokens)
            await revokeServiceToken(org.id, revokeAgent.id, tok.id)
          await refresh()
        }}
      />
      <ConfirmDialog
        open={!!confirmMode}
        onOpenChange={(o) => !o && setConfirmMode(undefined)}
        danger={!confirmMode?.write_without_confirmation}
        title={
          confirmMode?.write_without_confirmation
            ? t('Require confirmations for {name}?', { name: confirmMode.name })
            : t('Let {name} skip confirmations?', { name: confirmMode?.name })
        }
        description={
          confirmMode?.write_without_confirmation
            ? t('Its changes that need a confirmation wait for one again.')
            : t(
                'Its changes that normally need a confirmation, such as new goals, funnels or website settings, run directly. Changes that need an approval, such as deletions, still wait for a person.',
              )
        }
        confirm={
          confirmMode?.write_without_confirmation
            ? t('Require confirmations')
            : t('Skip confirmations')
        }
        onConfirm={async () => {
          if (!confirmMode) return
          await setWriteWithoutConfirmation(
            org.id,
            confirmMode.id,
            !confirmMode.write_without_confirmation,
          )
          await refresh()
        }}
      >
        {/* Propose turns a confirmation into an approval, which is never skipped: only direct tokens are affected. */}
        {confirmMode &&
          !confirmMode.write_without_confirmation &&
          !confirmMode.tokens.some((x) => x.restrictions?.write_mode === 'direct') && (
            <Banner>
              {t(
                'This only affects tokens whose write mode is “Make changes”. {name}’s tokens propose changes, the default for agents, so its changes keep waiting for an approval.',
                { name: confirmMode.name },
              )}
            </Banner>
          )}
        {!confirmMode?.write_without_confirmation && (
          <Banner tone="warning">
            {t(
              'A manipulated agent could then change your configuration without anyone noticing in time. Turn this on only for agents you trust, and keep its write mode on propose otherwise. You’ll confirm it’s you first.',
            )}
          </Banner>
        )}
      </ConfirmDialog>
      <ConfirmDialog
        open={revokeAll}
        onOpenChange={setRevokeAll}
        title={t('Revoke all AI access?')}
        description={t(
          'Every member’s MCP app is disconnected and every agent token revoked. Personal tokens, other service tokens and apps connected to the REST API stay; revoke those one by one. You’ll confirm it’s you first.',
        )}
        confirm={t('Revoke all')}
        onConfirm={async () => {
          await revokeAllAIAccess(org.id)
          await refresh()
        }}
      />
    </FormPage>
  )
}

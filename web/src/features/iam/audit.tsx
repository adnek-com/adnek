import { AlertTriangle, Ban, CircleX, Download } from 'lucide-react'
import { type ReactNode, useId, useState } from 'react'
import { CollectionPage, FormPage, NoAccess } from '@/components/settings/page'
import { rowEl } from '@/components/settings/row-focus'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import {
  DialogDescription,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { RelTime } from '@/components/ui/rel-time'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { save } from '@/features/export/export'
import { useSites } from '@/lib/api/client'
import { formatCount } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { useDebounced } from '@/lib/use-debounced'
import {
  type AuditEvent,
  type AuditFilters,
  type AuditVerify,
  errorText,
  exportAuditCsv,
  exportInstanceAuditCsv,
  holds,
  useAuditEvents,
  useAuditVerify,
  useCurrentOrg,
  useInstanceAuditEvents,
  useInstanceAuditVerify,
  useInstanceOrgs,
  useMe,
  useMembers,
  useServiceAccounts,
} from './api'

// Settings › Organization › Audit log: filter bar, table, detail panel, CSV export (audit:read). The same view serves
// Instance › Audit log (instance admins only): every org, an org filter and an Organization column.

/** Human labels of the audit action ids (internal/api, internal/oauth); unknown ids show as-is. */
export const ACTION_LABELS: Record<string, string> = {
  'auth.login': t('Signed in'),
  'auth.login_passkey': t('Signed in with a passkey'),
  'auth.login_totp': t('Signed in with an authenticator code'),
  'auth.login_recovery_code': t('Signed in with a recovery code'),
  'auth.logout': t('Signed out'),
  'auth.reauth': t('Confirmed identity'),
  'auth.password_reset': t('Reset password'),
  'auth.password_reset_requested': t('Requested a password reset'),
  'authz.denied': t('Access denied'),
  'instance.setup': t('Set up adnek'),
  'invitation.created': t('Invited someone'),
  'invitation.resent': t('Resent an invitation'),
  'invitation.revoked': t('Revoked an invitation'),
  'invitation.accepted': t('Accepted an invitation'),
  'mail.failed': t('Email not delivered'),
  'member.added': t('Added a member'),
  'member.disabled': t('Disabled a member'),
  'member.enabled': t('Enabled a member'),
  'member.removed': t('Removed a member'),
  'member.role_changed': t('Changed a member’s role'),
  'member.site_grant_set': t('Gave access to a website or app'),
  'member.site_grant_removed': t('Removed access to a website or app'),
  'mfa.passkey_added': t('Added a passkey'),
  'mfa.passkey_removed': t('Removed a passkey'),
  'mfa.passkey_renamed': t('Renamed a passkey'),
  'mfa.recovery_codes_generated': t('Created new recovery codes'),
  'mfa.totp_enabled': t('Turned on the authenticator app'),
  'mfa.totp_disabled': t('Turned off the authenticator app'),
  'oauth.client_registered': t('Registered an app'),
  'oauth.consent_granted': t('Connected an app'),
  'oauth.consent_denied': t('Declined an app'),
  'oauth.revoked': t('Disconnected an app'),
  'oauth.restrictions_changed': t('Changed what an app may do over MCP'),
  'ai_access.revoked_all': t('Revoked all AI access'),
  'oauth.code_reuse': t('App reused an authorization code'),
  'oauth.refresh_reuse': t('App reused a refresh token'),
  'oauth.client_credentials': t('Agent got an access token (OAuth client)'),
  'oauth.id_jag_exchanged': t('Connected an app through the identity provider'),
  'oauth.id_jag_refused': t('Refused an identity assertion grant'),
  'token.client_rotated': t('Rotated the credential of an OAuth client'),
  'sso.id_jag_changed': t('Changed identity assertion grants'),
  'policy.changed': t('Changed security policies'),
  'service_account.created': t('Created a service account'),
  'service_account.updated': t('Changed a service account'),
  'service_account.deleted': t('Deleted a service account'),
  'service_account.suspended': t('Suspended an agent: no supervisor'),
  'service_account.resumed': t('Gave a suspended agent a supervisor'),
  'session.revoked': t('Signed out a session'),
  'session.revoked_others': t('Signed out other sessions'),
  'site.created': t('Added a website or app'),
  'site.updated': t('Changed settings of a website or app'),
  'site.deleted': t('Deleted a website or app'),
  'token.created': t('Created an API token'),
  'token.revoked': t('Revoked an API token'),
  'token.restrictions_changed': t('Changed the MCP restrictions of an API token'),
  'user.created': t('Created an account'),
  'user.email_verified': t('Verified an email address'),
  'user.password_changed': t('Changed password'),
  'visits.read': t('Viewed visitor data'),
  'mcp.tool_called': t('Called an AI tool (MCP)'),
  'gdpr.searched': t('Searched for a person’s data'),
  'gdpr.exported': t('Exported a person’s data'),
  'gdpr.deleted': t('Deleted a person’s data'),
  'alert.created': t('Created an alert'),
  'alert.updated': t('Changed an alert'),
  'alert.deleted': t('Deleted an alert'),
  'alert.tested': t('Sent a test alert'),
  'annotation.created': t('Added an annotation'),
  'annotation.updated': t('Changed an annotation'),
  'annotation.deleted': t('Deleted an annotation'),
  'custom_dimension.created': t('Added a custom dimension'),
  'custom_dimension.updated': t('Changed a custom dimension'),
  'custom_dimension.deleted': t('Deleted a custom dimension'),
  'custom_report.created': t('Saved a report'),
  'custom_report.updated': t('Changed a saved report'),
  'custom_report.deleted': t('Deleted a saved report'),
  'goal.created': t('Added a goal'),
  'goal.updated': t('Changed a goal'),
  'goal.deleted': t('Deleted a goal'),
  'funnel.created': t('Added a funnel'),
  'funnel.updated': t('Changed a funnel'),
  'funnel.deleted': t('Deleted a funnel'),
  'segment.created': t('Saved a segment'),
  'segment.updated': t('Changed a segment'),
  'segment.deleted': t('Deleted a segment'),
  'calculated_metric.created': t('Added a calculated metric'),
  'calculated_metric.updated': t('Changed a calculated metric'),
  'calculated_metric.deleted': t('Deleted a calculated metric'),
  'dashboard.created': t('Added a dashboard'),
  'dashboard.updated': t('Changed a dashboard'),
  'dashboard.deleted': t('Deleted a dashboard'),
  'event_webhook.created': t('Added a webhook'),
  'event_webhook.updated': t('Changed a webhook'),
  'event_webhook.deleted': t('Deleted a webhook'),
  'event_webhook.tested': t('Sent a test webhook'),
  'notification_channel.created': t('Added a notification channel'),
  'notification_channel.updated': t('Changed a notification channel'),
  'notification_channel.deleted': t('Removed a notification channel'),
  'notification_channel.tested': t('Tested a notification channel'),
  'org.created': t('Created the organization'),
  'org.renamed': t('Renamed the organization'),
  'org.deleted': t('Deleted the organization'),
  'report.created': t('Created a scheduled report'),
  'report.updated': t('Changed a scheduled report'),
  'report.deleted': t('Deleted a scheduled report'),
  'report.tested': t('Sent a test report'),
  'share.created': t('Shared a dashboard'),
  'share.revoked': t('Revoked a dashboard link'),
  'site.events_deleted': t('Deleted the tracked data of a website or app'),
  'site.privacy_changed': t('Changed privacy settings'),
  'site.search_params_changed': t('Changed internal search settings'),
  'cross_site.changed': t('Changed recognizing visitors across websites and apps'),
  'cross_site.migrated': t('Moved shared visitor identity to the organization setting'),
  'cross_site.migration_needs_review': t(
    'Recognizing visitors across websites and apps needs a review',
  ),
  // Before 0.1.0, site groups held what is now the organization setting; old rows keep their action.
  'site_group.created': t('Changed recognizing visitors across websites and apps'),
  'site_group.updated': t('Changed recognizing visitors across websites and apps'),
  'site_group.deleted': t('Changed recognizing visitors across websites and apps'),
  'instance.audit_viewed': t('Viewed the instance audit log'),
  'instance.audit_exported': t('Exported the instance audit log'),
  'instance.admin_granted': t('Made someone an instance admin'),
  'instance.admin_revoked': t('Removed an instance admin'),
}

export const actionLabel = (id: string) => ACTION_LABELS[id] ?? id

/** The row's label: a group is created as a site, so its details tell them apart. */
export const eventLabel = (e: Pick<AuditEvent, 'action' | 'details'>) =>
  // Older entries carry rollup_site_ids, newer ones kind "group".
  e.action === 'site.created' && (e.details.kind === 'group' || e.details.rollup_site_ids)
    ? t('Added a group')
    : actionLabel(e.action)

/** The organization of an instance-wide row: its name, or what is left once it is gone. */
export const orgLabel = (e: Pick<AuditEvent, 'org_id' | 'org_name'>) =>
  e.org_name ||
  (e.org_id ? t('Organization #{org_id} (deleted)', { org_id: e.org_id }) : t('Instance'))

/** The action filter: a namespace prefix per category. */
const CATEGORIES = [
  { value: 'all', label: t('All actions') },
  { value: 'member.', label: t('Members') },
  { value: 'invitation.', label: t('Invitations') },
  { value: 'service_account.', label: t('Service accounts') },
  { value: 'token.', label: t('API tokens') },
  { value: 'oauth.', label: t('Connected apps') },
  { value: 'policy.', label: t('Security policies') },
  { value: 'site.', label: t('Websites and apps') },
  { value: 'gdpr.', label: t('GDPR requests') },
  { value: 'authz.', label: t('Denied access') },
  { value: 'mcp.', label: t('AI tool calls (MCP)') },
  { value: 'auth.', label: t('Sign-in') },
]

/** The instance view adds the operator's own actions. */
const INSTANCE_CATEGORIES = [...CATEGORIES, { value: 'instance.', label: t('Instance') }]

const RANGES = [
  { value: '1', label: t('Last 24 hours') },
  { value: '7', label: t('Last 7 days') },
  { value: '30', label: t('Last 30 days') },
  { value: '90', label: t('Last 90 days') },
  { value: '365', label: t('Last 12 months') },
]

const CREDENTIALS: Record<string, string> = {
  session: t('Browser session'),
  personal_token: t('Personal token'),
  service_token: t('Service token'),
  oauth: t('Connected app'),
  legacy_token: t('Legacy token'),
  assistant: t('Assistant'),
  stdio: t('Local MCP'),
}

/** "claude.ai" for a client metadata URL, else the id. */
const clientName = (id: string) => {
  try {
    return new URL(id).host
  } catch {
    return id
  }
}

export function actorName(e: AuditEvent): string {
  const a = e.actor
  if (a.type === 'system') return 'adnek'
  if (a.type === 'cli') return a.label || t('Command line')
  return a.name || a.label || (a.type === 'anonymous' ? t('Unknown') : `#${a.id}`)
}

function actorMeta(e: AuditEvent): string {
  const a = e.actor
  const parts: string[] = []
  if (a.name && a.label && a.label !== a.name) parts.push(a.label)
  if (a.type === 'service_account') parts.push(t('Service account'))
  if (a.credential_type)
    parts.push(
      a.credential_type === 'oauth' && a.oauth_client_id
        ? `App ${clientName(a.oauth_client_id)}`
        : (CREDENTIALS[a.credential_type] ?? a.credential_type),
    )
  return parts.join(' · ')
}

/** Success is the norm, so it stays quiet text; only denied and failed get a badge (G9). */
export function Outcome({ outcome }: { outcome: AuditEvent['outcome'] }) {
  if (outcome === 'success') return <span className="text-fg-subtle">{t('Success')}</span>
  if (outcome === 'denied')
    return (
      <Badge variant="warning">
        <Ban aria-hidden="true" />
        {t('Denied')}
      </Badge>
    )
  return (
    <Badge variant="danger">
      <CircleX aria-hidden="true" />
      {t('Failed')}
    </Badge>
  )
}

const absolute = (iso: string) =>
  new Intl.DateTimeFormat(currentLocale().locale, {
    dateStyle: 'medium',
    timeStyle: 'medium',
  }).format(new Date(iso))

/** Names for targets and sites from the lists the reader can see anyway (members, service accounts, sites). */
function useTargetLabel(org: number | undefined, perms: readonly string[]) {
  const members = useMembers(holds(perms, 'members:read') ? org : undefined)
  const sas = useServiceAccounts(org, holds(perms, 'service_accounts:manage'))
  const sites = useSites()
  const site = (id: number) =>
    sites.data?.find((s) => s.id === id)?.name ?? t('Website or app #{id}', { id })
  return {
    site,
    target(e: AuditEvent): string {
      const id = e.target_id ?? ''
      switch (e.target_type) {
        case undefined:
        case '':
          return '–'
        case 'user': {
          const m = members.data?.find((x) => String(x.user_id) === id)
          return m ? m.name || m.email : t('User #{id}', { id })
        }
        case 'service_account':
          return (
            sas.data?.find((x) => String(x.id) === id)?.name ?? t('Service account #{id}', { id })
          )
        case 'site':
          return site(Number(id))
        case 'invitation':
          return typeof e.details.email === 'string'
            ? e.details.email
            : t('Invitation #{id}', { id })
        case 'token':
          return t('Token #{id}', { id })
        case 'oauth_client':
          return clientName(id)
        case 'data_subject':
          return t('A person (pseudonymised)')
        default: {
          const name = e.target_type.replace(/_/g, ' ')
          const label = name.charAt(0).toUpperCase() + name.slice(1)
          return id ? `${label} #${id}` : label
        }
      }
    },
  }
}

export function AuditPane() {
  return <AuditLog />
}

/** Instance › Audit log: every organization's events; the API answers 404 to everyone but instance admins. */
export function InstanceAuditPane() {
  return <AuditLog instance />
}

function AuditLog({ instance = false }: { instance?: boolean }) {
  const org = useCurrentOrg()
  const me = useMe()
  const session = me.data?.credential_type === 'session'
  const perms = instance ? [] : (org?.permissions ?? [])
  const can = instance ? session && !!me.data?.user?.instance_admin : holds(perms, 'audit:read')
  const id = useId()
  const [orgFilter, setOrgFilter] = useState('all')
  const scopeOrg = orgFilter === 'all' ? undefined : Number(orgFilter)
  const orgs = useInstanceOrgs(can && instance)
  const [actorInput, setActorInput] = useState('')
  const actor = useDebounced(actorInput)
  const [category, setCategory] = useState('all')
  const [days, setDays] = useState('30')
  const [failuresOnly, setFailuresOnly] = useState(false)
  const filters: AuditFilters = {
    actor,
    action: category === 'all' ? undefined : category,
    days: Number(days),
    failuresOnly,
  }
  const orgQ = useAuditEvents(org?.id, filters, can && !instance)
  const instQ = useInstanceAuditEvents(scopeOrg, filters, can && instance)
  const q = instance ? instQ : orgQ
  const orgVerify = useAuditVerify(org?.id, can && !instance)
  const instVerify = useInstanceAuditVerify(scopeOrg, can && instance)
  const rows = q.data?.pages.flatMap((p) => p.events) ?? []
  const verify = instance ? instVerify : orgVerify
  const [openId, setOpenId] = useState<number>()
  // The event a chain break names opens even when it is not on a loaded page.
  const broken = verify.data?.break?.event
  const open = rows.find((r) => r.id === openId) ?? (broken?.id === openId ? broken : undefined)
  // Instance view: no org's member list applies, so targets show their kind and id.
  const { target, site } = useTargetLabel(instance ? undefined : org?.id, perms)

  if (!can)
    return (
      <FormPage title={t('Audit log')}>
        <NoAccess
          pane={instance ? t('The instance audit log') : t('The audit log')}
          reason={
            !session
              ? t('a browser sign-in')
              : instance
                ? t('instance administrator rights')
                : t('the owner or admin role')
          }
          signIn={!session}
        />
      </FormPage>
    )

  const columns: DataTableColumn<AuditEvent>[] = [
    {
      id: 'time',
      header: t('Time'),
      kind: 'dimension',
      sortable: false,
      className: 'w-32 max-md:w-24',
      value: (e) => e.occurred_at,
      title: (e) => absolute(e.occurred_at),
      render: (e) => <RelTime iso={e.occurred_at} />,
    },
    ...(instance
      ? [
          {
            id: 'org',
            header: t('Organization'),
            kind: 'metric',
            sortable: false,
            className: 'w-44 text-left font-normal text-fg-muted max-md:hidden',
            value: orgLabel,
            render: (e) => <span className="block truncate">{orgLabel(e)}</span>,
          } satisfies DataTableColumn<AuditEvent>,
        ]
      : []),
    {
      id: 'actor',
      header: t('Actor'),
      kind: 'metric',
      // Stays the emphasised column when the instance view puts Organization first.
      emphasis: true,
      sortable: false,
      className: 'w-auto text-left',
      value: actorName,
      render: (e) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{actorName(e)}</span>
          <span className="truncate text-callout font-normal text-fg-muted">{actorMeta(e)}</span>
        </span>
      ),
    },
    {
      id: 'action',
      header: t('Action'),
      kind: 'metric',
      sortable: false,
      className: 'w-auto text-left text-fg',
      value: (e) => e.action,
      // The human label only; the machine key is in the row detail (v3 §3).
      render: (e) => <span className="block truncate">{eventLabel(e)}</span>,
    },
    {
      id: 'target',
      header: t('Target'),
      kind: 'metric',
      sortable: false,
      className: 'w-44 text-left max-lg:hidden',
      value: target,
      render: (e) => <span className="block truncate">{target(e)}</span>,
    },
    {
      id: 'outcome',
      header: t('Result'),
      kind: 'metric',
      sortable: false,
      className: 'w-28 text-left max-md:w-24',
      value: (e) => e.outcome,
      render: (e) => <Outcome outcome={e.outcome} />,
    },
    {
      id: 'ip',
      header: t('IP address'),
      kind: 'metric',
      sortable: false,
      className: 'w-36 text-left max-md:hidden',
      value: (e) => e.ip ?? '',
      render: (e) => <span className="block truncate font-mono text-callout">{e.ip || '–'}</span>,
    },
  ]

  return (
    <CollectionPage
      title={t('Audit log')}
      lede={
        instance &&
        t('Events of every organization on this instance. Opening this log is recorded.')
      }
      action={
        (instance || org) && (
          <Button
            onClick={async () => {
              try {
                const blob =
                  instance || !org
                    ? await exportInstanceAuditCsv(scopeOrg, filters)
                    : await exportAuditCsv(org.id, filters)
                save(blob, 'audit-events.csv')
              } catch (e) {
                toast({
                  title: t('Couldn’t export the audit log. {error}', { error: errorText(e) }),
                  tone: 'error',
                })
              }
            }}
          >
            <Download aria-hidden="true" />
            {t('Export CSV')}
          </Button>
        )
      }
      // Server-side search: always shown, not only from 10 rows.
      search={{ value: actorInput, onChange: setActorInput, label: t('Find an actor'), rows: 10 }}
      toolbar={
        <div className="flex flex-wrap items-center gap-2">
          {instance && (
            <div className="w-52">
              <Combobox
                label={t('Organization')}
                value={orgFilter}
                onValueChange={setOrgFilter}
                searchPlaceholder={t('Find an organization…')}
                options={[
                  { value: 'all', label: t('All organizations') },
                  ...(orgs.data ?? []).map((o) => ({ value: String(o.id), label: o.name })),
                ]}
              />
            </div>
          )}
          <div className="w-44">
            <Select
              aria-label={t('Action')}
              value={category}
              onValueChange={setCategory}
              options={instance ? INSTANCE_CATEGORIES : CATEGORIES}
            />
          </div>
          <div className="w-40">
            <Select
              aria-label={t('Time range')}
              value={days}
              onValueChange={setDays}
              options={RANGES}
            />
          </div>
          <label
            htmlFor={`${id}-failures`}
            // 44 px hit area without growing the toolbar row.
            className="-my-1.5 flex min-h-11 cursor-pointer items-center gap-2 text-body text-fg"
          >
            <input
              id={`${id}-failures`}
              type="checkbox"
              checked={failuresOnly}
              onChange={(e) => setFailuresOnly(e.target.checked)}
              className="size-4 accent-(--primary)"
            />
            {t('Failures only')}
          </label>
        </div>
      }
      footnote={
        <>
          <Integrity
            q={verify}
            label={
              instance
                ? scopeOrg
                  ? (orgs.data?.find((o) => o.id === scopeOrg)?.name ?? `#${scopeOrg}`)
                  : t('Instance-level events')
                : undefined
            }
            onOpen={setOpenId}
          />
          {t(
            'IP addresses are shortened to their network after 30 days. Export CSV uses the same filters (up to 10,000 events).',
          )}
        </>
      }
      sheet={
        open && (
          <Sheet open onOpenChange={(o) => !o && setOpenId(undefined)}>
            <SheetContent
              aria-describedby={`${id}-desc`}
              onCloseAutoFocus={(ev) => {
                // Back to the event's row (table row, or the list row's button on phones).
                const target = rowEl(open.id)
                if (!target) return
                ev.preventDefault()
                target.focus()
              }}
            >
              <AuditDetails
                event={open}
                target={target(open)}
                site={site}
                org={instance ? orgLabel(open) : undefined}
                descId={`${id}-desc`}
              />
            </SheetContent>
          </Sheet>
        )
      }
    >
      <DataTable
        caption={t('Audit log events, newest first')}
        columns={columns}
        rows={rows}
        rowId={(e) => String(e.id)}
        // Server order (newest first); the columns do not sort.
        sort={{ id: '', desc: true }}
        onRowActivate={(e) => setOpenId(e.id)}
        rowHeight="double"
        chevron
        selectedId={open ? String(open.id) : undefined}
        listRow={{
          secondary: (e) =>
            instance
              ? `${eventLabel(e)} · ${actorName(e)} · ${orgLabel(e)}`
              : `${eventLabel(e)} · ${actorName(e)}`,
          trailing: (e) => <Outcome outcome={e.outcome} />,
        }}
        loading={q.isPending}
        loadingRows={6}
        error={q.isError ? errorText(q.error) : undefined}
        onRetry={() => void q.refetch()}
        empty={
          <EmptyState title={t('No events match these filters')}>
            {t('Try a longer time range or clear the filters.')}
          </EmptyState>
        }
      />
      {q.hasNextPage && (
        <div className="flex justify-center border-t p-2">
          <Button loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
            {t('Load more')}
          </Button>
        </div>
      )}
    </CollectionPage>
  )
}

type ChainBreak = NonNullable<AuditVerify['break']>

/** The break in words: by the event's time when it still exists, else by its position in the chain. */
const breakText = (b: ChainBreak) => {
  const when = b.occurred_at ? absolute(b.occurred_at) : undefined
  const seq = formatCount(b.seq)
  switch (b.reason) {
    case 'altered':
      return when
        ? t('Integrity check failed: the event of {when} was changed after it was recorded.', {
            when,
          })
        : t(
            'Integrity check failed: the event at chain position {seq} was changed after it was recorded.',
            { seq },
          )
    case 'unlinked':
      return when
        ? t('Integrity check failed: the event of {when} does not follow the event before it.', {
            when,
          })
        : t(
            'Integrity check failed: the event at chain position {seq} does not follow the event before it.',
            { seq },
          )
    case 'missing':
      return when
        ? t('Integrity check failed: events before the event of {when} were deleted.', { when })
        : t('Integrity check failed: events before chain position {seq} were deleted.', { seq })
    default:
      return t(
        'Integrity check failed: the newest events from chain position {seq} on were deleted.',
        { seq },
      )
  }
}

/** One line above the footnote: the hash-chain check (silent while it runs). label names the chain (instance view). */
function Integrity({
  q,
  label,
  onOpen,
}: {
  q: { data?: AuditVerify; isError: boolean }
  label?: string
  onOpen: (id: number) => void
}) {
  if (q.isError)
    return <span className="block">{t('Couldn’t check the audit log’s integrity.')}</span>
  const v = q.data
  if (!v) return null
  const prefix = label ? `${label}: ` : ''
  if (v.break) {
    const ev = v.break.event
    return (
      <span role="status" className="flex flex-wrap items-center gap-x-1.5 text-danger">
        <AlertTriangle aria-hidden="true" className="size-4 shrink-0" />
        {prefix + breakText(v.break)}
        {ev && (
          <Button variant="link" onClick={() => onOpen(ev.id)}>
            {t('Show event {id}', { id: String(ev.id) })}
          </Button>
        )}
      </span>
    )
  }
  return (
    <span className="block">
      {prefix +
        t('Integrity checked: {n} chained events, none changed or deleted.', {
          n: formatCount(v.events),
        })}
    </span>
  )
}

/** The detail panel: every field of the event and its details as a readable list. */
function AuditDetails({
  event: e,
  target,
  site,
  org,
  descId,
}: {
  event: AuditEvent
  target: string
  site: (id: number) => string
  /** Instance view: the event's organization. */
  org?: string
  descId: string
}) {
  const a = e.actor
  const facts: [string, ReactNode][] = [
    [t('When'), `${absolute(e.occurred_at)}`],
    [t('Result'), <Outcome key="o" outcome={e.outcome} />],
    ...(org ? [[t('Organization'), org] as [string, string]] : []),
    [t('Actor'), actorName(e)],
    ...(a.label && a.label !== actorName(e)
      ? [[t('Recorded as'), a.label] as [string, string]]
      : []),
    [t('Actor type'), a.type.replace('_', ' ')],
    ...(a.credential_type
      ? [
          [
            t('Signed in with'),
            `${CREDENTIALS[a.credential_type] ?? a.credential_type}${a.credential_id ? ` #${a.credential_id}` : ''}`,
          ] as [string, string],
        ]
      : []),
    ...(a.oauth_client_id ? [[t('App'), a.oauth_client_id] as [string, string]] : []),
    ...(actionLabel(e.action) !== e.action
      ? [
          [
            t('Action key'),
            <code key="a" className="font-mono text-callout">
              {e.action}
            </code>,
          ] as [string, ReactNode],
        ]
      : []),
    ...(e.target_type ? [[t('Target'), target] as [string, string]] : []),
    ...(e.site_id ? [[t('Website or app'), site(e.site_id)] as [string, string]] : []),
    [t('IP address'), e.ip || '–'],
    [t('Browser'), e.user_agent || '–'],
    ...(e.request_id ? [[t('Request ID'), e.request_id] as [string, string]] : []),
    [t('Event ID'), String(e.id)],
  ]
  const details = Object.entries(e.details)
  return (
    <>
      <DialogHeader>
        <DialogTitle>{eventLabel(e)}</DialogTitle>
        <DialogDescription id={descId}>
          {actorName(e)} · <RelTime iso={e.occurred_at} />
        </DialogDescription>
      </DialogHeader>
      <FactTable rows={facts} />
      <section aria-labelledby={`${descId}-details`} className="flex flex-col gap-2">
        <h3 id={`${descId}-details`} className="text-headline text-fg-muted">
          {t('Details')}
        </h3>
        {details.length === 0 ? (
          <p className="text-callout text-fg-muted">{t('No further details.')}</p>
        ) : (
          <FactTable
            rows={details.map(([k, v]) => [k.replace(/_/g, ' '), <DetailValue key={k} v={v} />])}
          />
        )}
      </section>
    </>
  )
}

function FactTable({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[minmax(0,9rem)_minmax(0,1fr)] gap-x-4 gap-y-2 text-body">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-fg-subtle first-letter:uppercase">{k}</dt>
          <dd className="min-w-0 break-words text-fg">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

/** A details value: text as is, lists comma-separated, objects as indented JSON. */
function DetailValue({ v }: { v: unknown }) {
  if (v === null || v === undefined || v === '') return <span className="text-fg-subtle">–</span>
  if (typeof v === 'boolean') return <>{v ? t('Yes') : t('No')}</>
  if (typeof v === 'string' || typeof v === 'number') return <>{String(v)}</>
  if (Array.isArray(v) && v.every((x) => typeof x !== 'object'))
    return <>{v.length ? v.join(', ') : '–'}</>
  return (
    <pre className="overflow-x-auto rounded-md bg-subtle p-2 font-mono text-caption whitespace-pre-wrap">
      {JSON.stringify(v, null, 2)}
    </pre>
  )
}

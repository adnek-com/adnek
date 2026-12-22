import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Bot } from 'lucide-react'
import { useState } from 'react'
import {
  Aside,
  CollectionPage,
  FactList,
  FormPage,
  NoAccess,
  Section,
} from '@/components/settings/page'
import { ShowOnce } from '@/components/settings/show-once'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { RelTime } from '@/components/ui/rel-time'
import { errorText, useMe } from '@/features/iam/api'
import { keys } from '@/lib/api/keys'
import { formatCount, formatDateTime } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  type Approval,
  type ApprovalChange,
  approveApproval,
  type DiffField,
  denyApproval,
  type IngestTokenSecret,
  useApproval,
  useMyApprovals,
} from './api'

// MCP approvals and agent proposals (MCP concept §6.7, §7, §6.8): the list (Settings › Approvals, AI access) and the
// approval page /approve/<id>. adnek shows its own diff of every change; the agent's text stands apart, marked as
// written by the AI client, and is never rendered as links or markup.

/** Who asked, in plain words. */
export function requesterText(a: Approval): string {
  const r = a.requester
  switch (r.credential_type) {
    case 'oauth':
      return t('{client} for you', { client: hostOf(r.name) })
    case 'personal_token':
    case 'stdio':
      return t('Your API token')
  }
  if (r.kind === 'agent')
    return r.group
      ? t('Agent {name} ({group})', { name: r.name, group: r.group })
      : t('Agent {name}', { name: r.name })
  return t('Service account {name}', { name: r.name })
}

const hostOf = (client: string) => {
  try {
    return new URL(client).hostname
  } catch {
    return client
  }
}

const statusLabel: Record<Approval['status'], string> = {
  open: t('Waiting'),
  approved: t('Approved'),
  denied: t('Denied'),
  expired: t('Expired'),
  failed: t('Failed'),
  stale: t('Outdated'),
}

function StatusBadge({ status }: { status: Approval['status'] }) {
  const variant = status === 'failed' ? 'danger' : status === 'open' ? 'warning' : undefined
  return <Badge variant={variant}>{statusLabel[status]}</Badge>
}

/**
 * What an approval is called: a proposal's title (the agent's, shown as plain text), or for changes adnek's own words
 * only, the action and kind of object of one change or the number of changes, never a name the client chose.
 */
export function approvalTitle(a: Approval): string {
  if (a.kind === 'proposal') return a.title
  const [first] = a.changes
  if (a.changes.length !== 1 || !first) return t('{count} changes', { count: a.changes.length })
  const d = first.diff
  return `${actionLabel[d.action] ?? d.action} ${headingObject[d.object] ?? objectLabel[d.object] ?? d.object}`
}

/** When an open approval expires, in the browser's time zone. */
function Until({ iso }: { iso: string }) {
  return (
    <time dateTime={iso}>
      {formatDateTime(iso, Intl.DateTimeFormat().resolvedOptions().timeZone)}
    </time>
  )
}

const changesText = (a: Approval) =>
  a.changes.length ? t('{count} changes', { count: a.changes.length }) : t('Text only')

/** A list of approvals: each row opens its approval page. */
export function ApprovalTable({
  caption,
  rows,
  loading,
  error,
  onRetry,
  empty,
}: {
  caption: string
  rows: Approval[]
  loading: boolean
  error?: string
  onRetry: () => void
  empty: React.ReactNode
}) {
  const navigate = useNavigate()
  const columns: DataTableColumn<Approval>[] = [
    {
      id: 'title',
      header: t('Change or proposal'),
      kind: 'dimension',
      value: (a) => approvalTitle(a),
      title: (a) => approvalTitle(a),
      render: (a) => (
        <>
          <span className="flex min-w-0 items-center gap-2 font-medium">
            <span className="truncate">{approvalTitle(a)}</span>
            {a.kind === 'proposal' && <Badge>{t('Proposal')}</Badge>}
            {a.status !== 'open' && <StatusBadge status={a.status} />}
          </span>
          <span className="truncate text-callout text-fg-muted">{requesterText(a)}</span>
        </>
      ),
    },
    {
      id: 'changes',
      header: t('Changes'),
      kind: 'metric',
      className: 'w-32 text-left font-normal text-fg',
      value: (a) => a.changes.length,
      render: (a) => changesText(a),
    },
    {
      id: 'expires',
      header: t('Expires'),
      kind: 'metric',
      className: 'w-32 text-left font-normal text-fg',
      value: (a) => a.expires_at,
      render: (a) => <Until iso={a.expires_at} />,
    },
  ]
  return (
    <DataTable
      caption={caption}
      columns={columns}
      rows={rows}
      rowId={(a) => a.id}
      rowHeight="double"
      chevron
      onRowActivate={(a) =>
        void navigate({ to: '/approve/$approvalId', params: { approvalId: a.id } })
      }
      loading={loading}
      loadingRows={2}
      error={error}
      onRetry={onRetry}
      listRow={{ secondary: changesText, trailing: (a) => <Until iso={a.expires_at} /> }}
      empty={empty}
    />
  )
}

/** Settings › Approvals: what waits for my decision, in every organization. */
export function ApprovalsPane() {
  const me = useMe()
  const list = useMyApprovals()
  if (me.data && me.data.credential_type !== 'session')
    return (
      <FormPage title={t('Approvals')}>
        <NoAccess pane={t('Approvals')} reason={t('a browser sign-in')} signIn />
      </FormPage>
    )
  return (
    <CollectionPage
      title={t('Approvals')}
      lede={t(
        'Changes and proposals from AI clients and agents that wait for your decision. Open one to see what it changes.',
      )}
    >
      <ApprovalTable
        caption={t('Approvals waiting for you')}
        rows={list.data ?? []}
        loading={list.isPending}
        error={list.isError ? errorText(list.error) : undefined}
        onRetry={() => void list.refetch()}
        empty={
          <EmptyState title={t('Nothing waits for you')}>
            {t('When an AI client or an agent you supervise asks for a change, it appears here.')}
          </EmptyState>
        }
      />
    </CollectionPage>
  )
}

/**
 * A diff value: text (and lists of text, e.g. named recipients) as is, anything else as code; missing values as a dash.
 * Recipients the server named with the viewer's own rights (resolved, by ref) replace the requester's masked labels.
 */
function Value({
  v,
  refs,
  resolved,
}: {
  v: unknown
  refs?: string[] | null
  resolved?: Record<string, string>
}) {
  if (v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0))
    return (
      <>
        <span aria-hidden="true">–</span>
        <span className="sr-only">{t('not set')}</span>
      </>
    )
  if (typeof v === 'string') return <span className="break-words">{v}</span>
  if (Array.isArray(v) && v.every((x) => typeof x === 'string'))
    return (
      <span className="break-words">
        {v.map((x, i) => (refs?.[i] && resolved?.[refs[i]]) || x).join(', ')}
      </span>
    )
  if (typeof v === 'number') return <span className="tabular-nums">{formatCount(v)}</span>
  return <code className="font-mono break-all">{JSON.stringify(v)}</code>
}

const actionLabel: Record<string, string> = {
  create: t('Create'),
  update: t('Change'),
  delete: t('Delete'),
  send: t('Send'),
}

const objectLabel: Record<string, string> = {
  annotation: t('annotation'),
  segment: t('segment'),
  goal: t('goal'),
  site: t('website or app'),
  dashboard: t('dashboard'),
  report: t('saved report'),
  funnel: t('funnel'),
  calculated_metric: t('calculated metric'),
  custom_dimension: t('custom dimension'),
  site_search: t('internal search of'),
  publishable_key: t('publishable key'),
  error_group: t('error group'),
  alert: t('alert'),
  scheduled_report: t('scheduled report'),
  event_webhook: t('event webhook'),
  test_message: t('test message'),
  privacy: t('privacy settings of'),
  tracking: t('tracking settings of'),
  ingest_token: t('ingest token'),
  invitation: t('invitation'),
}

/** Objects whose diff title reads on into the label, as headings without one. */
const headingObject: Record<string, string> = {
  site_search: t('Internal search'),
  privacy: t('privacy settings'),
  tracking: t('tracking settings'),
}

/** The tool whose approval creates an ingest token; its secret comes back once, in the approve answer. */
const INGEST_TOKEN_TOOL = 'request_ingest_token'

/** The tool whose approval invites someone: adnek sends the email only then, in the approver's name. */
const INVITE_TOOL = 'invite_member'

/** adnek's own diff of one change; resolved names its recipients with the viewer's rights (approval page). */
function ChangeDiff({
  change,
  resolved,
}: {
  change: ApprovalChange
  resolved?: Record<string, string>
}) {
  const d = change.diff
  const title = d.label
    ? `${actionLabel[d.action] ?? d.action} ${objectLabel[d.object] ?? d.object} “${d.label}”`
    : `${actionLabel[d.action] ?? d.action} ${headingObject[d.object] ?? objectLabel[d.object] ?? d.object}`
  // One column for a new or a deleted object (its values), two for a change (before, after).
  const cols: {
    head: string
    v: (f: DiffField) => unknown
    refs: (f: DiffField) => string[] | null | undefined
    muted?: boolean
  }[] =
    d.action === 'create'
      ? [{ head: t('Value'), v: (f) => f.after, refs: (f) => f.after_refs }]
      : d.action === 'delete'
        ? [{ head: t('Now'), v: (f) => f.before, refs: (f) => f.before_refs }]
        : [
            { head: t('Before'), v: (f) => f.before, refs: (f) => f.before_refs, muted: true },
            { head: t('After'), v: (f) => f.after, refs: (f) => f.after_refs },
          ]
  // What approving does beyond the diff, in adnek's words.
  const note =
    change.tool === INGEST_TOKEN_TOOL
      ? t(
          'Approving creates a service token that can only send events (ingest:write) to this website or app, on the service account “Server-side tracking” (created if missing). Its secret is shown once, here.',
        )
      : change.tool === INVITE_TOOL
        ? t(
            'Approving invites this person in your name: adnek emails the invitation now, and they join with the role shown once they accept. The requester never sees the invitation link.',
          )
        : undefined
  return (
    <Card clip>
      <div className="flex min-h-11 items-center gap-2 border-b px-(--card-p) py-2">
        <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
        {change.destructive && <Badge variant="danger">{t('Deletes')}</Badge>}
        <code className="font-mono text-callout text-fg-muted">{change.tool}</code>
      </div>
      {note && (
        <p
          className={cn(
            'px-(--card-p) py-2 text-callout text-fg-muted',
            d.fields.length > 0 && 'border-b',
          )}
        >
          {note}
        </p>
      )}
      {d.fields.length > 0 && (
        <table className="w-full text-callout">
          <caption className="sr-only">{title}</caption>
          <thead>
            <tr className="text-left text-fg-muted">
              <th scope="col" className="w-40 px-(--card-p) py-2 font-normal">
                {t('Field')}
              </th>
              {cols.map((c) => (
                <th key={c.head} scope="col" className="px-(--card-p) py-2 font-normal">
                  {c.head}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y">
            {d.fields.map((f) => (
              <tr key={f.field} className="align-top">
                <th scope="row" className="px-(--card-p) py-2 text-left font-normal">
                  <code className="font-mono">{f.field}</code>
                </th>
                {cols.map((c) => (
                  <td
                    key={c.head}
                    className={cn('px-(--card-p) py-2', c.muted ? 'text-fg-muted' : 'text-fg')}
                  >
                    <Value v={c.v(f)} refs={c.refs(f)} resolved={resolved} />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  )
}

/** The client's own words, apart from adnek's diff and marked as such; plain text only. */
function Untrusted({ a }: { a: Approval }) {
  const title = a.kind === 'proposal' ? a.title : '' // a change's title is adnek's own summary
  if (!title && !a.rationale && a.evidence.length === 0) return null
  return (
    <Section title={t('Written by the AI client')}>
      <div className="rounded-lg border border-warning-border bg-card px-(--card-p) py-3 text-callout">
        <p className="mb-2 flex items-center gap-2 text-fg-muted">
          <Bot aria-hidden="true" className="size-4 shrink-0" />
          {t(
            'This text comes from the AI client, not from adnek. Decide on the changes above, not on this text.',
          )}
        </p>
        {title && (
          <p className="mb-1 whitespace-pre-wrap break-words font-medium text-fg">{title}</p>
        )}
        {a.rationale && <p className="whitespace-pre-wrap break-words text-fg">{a.rationale}</p>}
        {a.evidence.length > 0 && (
          <ul className="mt-3 flex flex-col gap-1.5">
            {a.evidence.map((e, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: evidence has no id and never reorders
              <li key={i} className="flex min-w-0 flex-wrap items-baseline gap-2">
                {e.tool && <code className="font-mono text-fg">{e.tool}</code>}
                {e.args && (
                  <code className="min-w-0 break-all font-mono text-fg-muted">
                    {JSON.stringify(e.args)}
                  </code>
                )}
                {e.note && (
                  <span className="whitespace-pre-wrap break-words text-fg">{e.note}</span>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </Section>
  )
}

/** /approve/<id>: adnek's diff, the client's text apart, Approve and Deny for the person it waits for. */
export function ApprovalPage({ id }: { id: string }) {
  const q = useApproval(id)
  const qc = useQueryClient()
  const [busy, setBusy] = useState<'approve' | 'deny'>()
  const [error, setError] = useState<string>()
  // The secret of an approved ingest token: only in this state, never in the query cache, storage or URL.
  const [ingest, setIngest] = useState<IngestTokenSecret>()
  const a = q.data
  if (q.isPending)
    return (
      <FormPage title={t('Approval')}>
        <div aria-busy="true" className="h-40 rounded-lg border bg-card" />
      </FormPage>
    )
  if (!a)
    return (
      <FormPage title={t('Approval')}>
        <EmptyState title={t('This approval couldn’t load')}>
          {t('It may be for someone else, or the link is wrong.')}
        </EmptyState>
      </FormPage>
    )
  const decide = async (what: 'approve' | 'deny') => {
    setBusy(what)
    setError(undefined)
    try {
      const { ingest_token, ...next } = await (what === 'approve'
        ? approveApproval(id)
        : denyApproval(id))
      qc.setQueryData(['approval', id], next)
      setIngest(ingest_token)
      void qc.invalidateQueries({ queryKey: keys.me('approvals') })
      void qc.invalidateQueries({ queryKey: keys.org(a.org_id, 'approvals') })
    } catch (e) {
      setError(errorText(e))
      void qc.invalidateQueries({ queryKey: ['approval', id] }) // a stale approval is closed now
    } finally {
      setBusy(undefined)
    }
  }
  const proposal = a.kind === 'proposal'
  const approveLabel = !proposal
    ? t('Approve')
    : a.changes.length
      ? t('Approve and apply')
      : t('Accept')
  return (
    <FormPage
      title={proposal ? t('Proposal from {name}', { name: requesterText(a) }) : approvalTitle(a)}
      lede={
        a.status === 'open'
          ? a.changes.length
            ? t('Approving runs the changes now, with your rights and those of the requester.')
            : t('A proposal without changes in adnek: accept it when you have acted on it.')
          : undefined
      }
      actions={
        a.can_decide && (
          <>
            <Button onClick={() => void decide('deny')} loading={busy === 'deny'} disabled={!!busy}>
              {proposal && !a.changes.length ? t('Dismiss') : t('Deny')}
            </Button>
            <Button
              variant="primary"
              onClick={() => void decide('approve')}
              loading={busy === 'approve'}
              disabled={!!busy}
            >
              {approveLabel}
            </Button>
          </>
        )
      }
      banner={
        error ? (
          <Banner tone="danger">{error}</Banner>
        ) : a.status === 'failed' ? (
          <Banner tone="danger">
            {t('Approved, but a change failed: {error}', { error: a.error ?? '' })}
          </Banner>
        ) : a.status === 'stale' ? (
          <Banner tone="warning">
            {t(
              'Nothing ran: what it would change was changed since it was requested ({error}). The requester can ask again.',
              { error: a.error ?? '' },
            )}
          </Banner>
        ) : a.status === 'approved' ? (
          <Banner tone="success">
            {a.changes.length ? t('Approved. The changes ran.') : t('Accepted.')}
          </Banner>
        ) : undefined
      }
      aside={
        <Aside title={t('Request')}>
          <FactList
            facts={[
              { label: t('From'), value: requesterText(a) },
              { label: t('Status'), value: <StatusBadge status={a.status} /> },
              { label: t('Asked'), value: <RelTime iso={a.created_at} /> },
              {
                label: a.status === 'open' ? t('Expires') : t('Decided'),
                value:
                  a.status === 'open' ? (
                    <Until iso={a.expires_at} />
                  ) : (
                    <RelTime iso={a.decided_at ?? a.expires_at} />
                  ),
              },
            ]}
          />
          {a.status === 'open' && !a.can_decide && (
            <p className="text-callout text-fg-muted">
              {t('This waits for the person who asked, or for the agent’s supervisor or an owner.')}
            </p>
          )}
          {a.step_up && a.status === 'open' && (
            <p className="text-callout text-fg-muted">
              {a.destructive
                ? t('It deletes something: you’ll confirm it’s you first.')
                : a.changes.some((c) => c.tool === INVITE_TOOL)
                  ? t('It invites someone: you’ll confirm it’s you first.')
                  : t('It creates a secret: you’ll confirm it’s you first.')}
            </p>
          )}
        </Aside>
      }
    >
      {a.changes.length > 0 && (
        <Section title={t('What changes')}>
          <div className="flex flex-col gap-3">
            {a.changes.map((c, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: changes have no id and never reorder
              <ChangeDiff key={i} change={c} resolved={a.resolved} />
            ))}
          </div>
        </Section>
      )}
      <Untrusted a={a} />
      {ingest && (
        <Dialog open onOpenChange={() => undefined}>
          <DialogContent size="md" hideClose>
            <ShowOnce
              secret={ingest.token}
              title={t('Ingest token created')}
              description={t('“{name}” can only send events to this website or app.', {
                name: ingest.name,
              })}
              warning={t(
                'This is the only time the token is shown: adnek keeps no copy, and the AI client that asked never sees it.',
              )}
              usage={tr('Put it into the server’s .env as {line} and never commit that file.', {
                line: <code className="font-mono">{`${ingest.env_var}=…`}</code>,
              })}
              onDone={() => setIngest(undefined)}
            />
          </DialogContent>
        </Dialog>
      )}
    </FormPage>
  )
}

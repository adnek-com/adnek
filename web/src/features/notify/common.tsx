import { Link } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { CheckRow, RelTime } from '@/features/iam/common'
import { t, tr } from '@/lib/i18n'
import {
  type Channel,
  type Delivery,
  deliveryStatus,
  EVENT_LABEL,
  kindLabel,
  type Recipient,
  useDeliveries,
} from './notify-api'

/**
 * Notify (notifications.md §3.2 field 5, N3): members as checkboxes (search from 9), then channels.
 * Members with an unverified address are listed but disabled. The error sits on the fieldset.
 */
export function TargetsFieldset({
  legend = t('Notify'),
  recipients,
  channels,
  members,
  channelIds,
  onMembers,
  onChannels,
  error,
  meId,
  loading,
}: {
  legend?: string
  recipients: Recipient[]
  channels?: Channel[]
  members: number[]
  channelIds?: number[]
  onMembers: (ids: number[]) => void
  onChannels?: (ids: number[]) => void
  error?: string
  meId?: number
  loading?: boolean
}) {
  const id = useId()
  const [q, setQ] = useState('')
  const toggle = (list: number[], v: number, on: boolean) =>
    on ? [...list, v] : list.filter((x) => x !== v)
  const sorted = [...recipients].sort((a, b) =>
    a.user_id === meId
      ? -1
      : b.user_id === meId
        ? 1
        : (a.name || a.email).localeCompare(b.name || b.email),
  )
  const query = q.trim().toLowerCase()
  const shown = query
    ? sorted.filter((r) => `${r.name} ${r.email}`.toLowerCase().includes(query))
    : sorted
  return (
    <fieldset
      className="flex min-w-0 flex-col gap-1"
      aria-describedby={error ? `${id}-error` : undefined}
      aria-invalid={error ? true : undefined}
      data-invalid={error ? true : undefined}
    >
      <legend className="mb-1 text-headline text-fg">{legend}</legend>
      <p className="text-callout text-fg-muted">
        {t('People get an email; only organization members with a verified address can be chosen.')}
      </p>
      {recipients.length > 8 && (
        <Input
          aria-label={t('Find a person')}
          placeholder={t('Find a person…')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          className="mt-1"
        />
      )}
      {loading && <Skeleton className="h-11 w-full" />}
      <div className="flex flex-col">
        {shown.map((r) => (
          <CheckRow
            key={r.user_id}
            id={`${id}-m${r.user_id}`}
            label={
              <>
                {r.name || r.email}
                {r.user_id === meId && <span className="text-fg-muted"> {t('(you)')}</span>}
              </>
            }
            description={
              r.verified
                ? r.name
                  ? r.email
                  : undefined
                : t('{value}Email not verified', { value: r.name ? `${r.email} · ` : '' })
            }
            disabled={!r.verified && !members.includes(r.user_id)}
            checked={members.includes(r.user_id)}
            onChange={(on) => onMembers(toggle(members, r.user_id, on))}
          />
        ))}
      </div>
      {channels && onChannels && (
        <>
          <p className="mt-2 text-callout text-fg-muted">
            {tr('Channels post to Slack, Microsoft Teams or your webhook. {link}', {
              link: (
                <Link
                  to="/settings/$pane"
                  params={{ pane: 'channels' }}
                  className="text-fg underline"
                >
                  {t('Manage channels')}
                </Link>
              ),
            })}
          </p>
          {channels.length === 0 && (
            <p className="text-callout text-fg-muted">{t('No channels yet.')}</p>
          )}
          {channels.map((c) => (
            <CheckRow
              key={c.id}
              id={`${id}-c${c.id}`}
              label={c.name}
              description={`${kindLabel(c.kind)} · ${c.host}`}
              checked={(channelIds ?? []).includes(c.id)}
              onChange={(on) => onChannels(toggle(channelIds ?? [], c.id, on))}
            />
          ))}
        </>
      )}
      {error && (
        <p id={`${id}-error`} role="alert" className="text-callout text-danger">
          {error}
        </p>
      )}
    </fieldset>
  )
}

/** "Recent deliveries" in a sheet (notifications.md §3.2 field 7). */
export function DeliveryLog({
  orgId,
  alertId,
  reportId,
  webhookId,
}: {
  orgId: number
  alertId?: number
  reportId?: number
  webhookId?: number
}) {
  const log = useDeliveries(orgId, {
    alert_id: alertId,
    report_id: reportId,
    webhook_id: webhookId,
  })
  const rows = log.data ?? []
  return (
    <section aria-labelledby="deliveries-h" className="flex flex-col gap-1.5">
      <h3 id="deliveries-h" className="text-headline text-fg">
        {t('Recent deliveries')}
      </h3>
      {log.isPending ? (
        <Skeleton className="h-11 w-full" />
      ) : log.isError ? (
        <p className="text-callout text-danger">{t('Couldn’t load deliveries.')}</p>
      ) : rows.length === 0 ? (
        <p className="text-callout text-fg-muted">{t('Nothing sent yet.')}</p>
      ) : (
        <ul className="flex flex-col divide-y rounded-md border">
          {rows.map((d) => (
            <DeliveryRow key={d.id} d={d} />
          ))}
        </ul>
      )}
    </section>
  )
}

export function DeliveryRow({ d }: { d: Delivery }) {
  const s = deliveryStatus(d)
  return (
    <li className="flex min-h-11 flex-col gap-0.5 px-3 py-2">
      <span className="flex flex-wrap items-baseline justify-between gap-x-3 text-body">
        <span className="min-w-0 truncate">
          {EVENT_LABEL[d.event] ?? d.event} · {d.target}
        </span>
        <span className="text-callout text-fg-muted tabular-nums">
          <RelTime iso={d.sent_at ?? d.created_at} />
        </span>
      </span>
      <span className={`text-callout ${s.tone}`}>
        <span aria-hidden="true">{s.icon} </span>
        {s.text}
      </span>
    </li>
  )
}

import type { UseQueryResult } from '@tanstack/react-query'
import { Badge } from '@/components/ui/badge'
import {
  DialogDescription,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { formatDuration } from '@/lib/format'
import { t } from '@/lib/i18n'
import { deviceText, fullTime, money, placeText, shortDay, VisitRow } from './visit-row'
import { type ProfileSummary, pseudonym, useUserProfile, useVisitor } from './visits-api'

interface PanelProps {
  siteId: number
  tz: string
  currency: string
  returnTo?: HTMLElement | null
  onClose: () => void
}

/**
 * The visitor profile: a side panel with the pseudonym, its lifetime
 * in words, totals, devices, locations, goals and the visits. Esc closes; focus returns to the
 * pseudonym button (`returnTo`).
 */
export function VisitorPanel({ visitorKey, ...props }: PanelProps & { visitorKey: string }) {
  const q = useVisitor(props.siteId, visitorKey)
  const p = q.data
  return (
    <ProfileSheet
      {...props}
      q={q}
      name={t('Visitor {pseudonym}', { pseudonym: pseudonym(visitorKey) })}
      badge={p && (p.persistent ? t('Consented id') : t('Daily pseudonym'))}
      description={
        !p
          ? t('Pseudonymous visitor. Viewing this profile is recorded in the audit log.')
          : p.persistent
            ? t(
                'This visitor agreed to be recognised, so their id is kept across days. Visits of the last 366 days are shown.',
              )
            : t(
                'Without consent the visitor id changes every day, so this profile covers one day only. The same person on another day is a different visitor here.',
              )
      }
      errorTitle={t("This visitor couldn't load.")}
    />
  )
}

/**
 * The user profile (P-08): every visit with one pseudonymised user id, from all its devices, in the
 * same panel as a visitor profile. Opened from the User IDs report.
 */
export function UserPanel({ userId, ...props }: PanelProps & { userId: string }) {
  const q = useUserProfile(props.siteId, userId)
  const p = q.data
  return (
    <ProfileSheet
      {...props}
      q={q}
      name={t('User {id}', { id: userId.slice(0, 8) })}
      badge={t('User ID')}
      description={
        p
          ? t(
              '{count} browsers or devices. Visits with this user ID in the last 366 days are shown.',
              {
                count: p.visitors,
              },
            )
          : t('Pseudonymous user. Viewing this profile is recorded in the audit log.')
      }
      errorTitle={t("This user couldn't load.")}
    />
  )
}

function ProfileSheet({
  siteId,
  tz,
  currency,
  returnTo,
  onClose,
  q,
  name,
  badge,
  description,
  errorTitle,
}: PanelProps & {
  q: UseQueryResult<ProfileSummary, unknown>
  name: string
  badge?: string | false
  description: string
  errorTitle: string
}) {
  return (
    <Sheet open onOpenChange={(o) => !o && onClose()}>
      <SheetContent
        variant="overlay"
        aria-describedby="profile-lifetime"
        onCloseAutoFocus={(e) => {
          if (returnTo?.isConnected) {
            e.preventDefault()
            returnTo.focus()
          }
        }}
      >
        <DialogHeader>
          <DialogTitle className="flex flex-wrap items-center gap-2">
            <span className="font-mono">{name}</span>
            {badge && <Badge>{badge}</Badge>}
          </DialogTitle>
          <DialogDescription id="profile-lifetime">{description}</DialogDescription>
        </DialogHeader>
        {q.isPending ? (
          <div className="flex flex-col gap-3">
            <Skeleton className="h-16 w-full" />
            <Skeleton className="h-24 w-full" />
          </div>
        ) : q.isError ? (
          <EmptyState
            error
            title={errorTitle}
            className="px-0"
            onRetry={() => q.refetch()}
            details={q.error instanceof Error ? q.error.message : undefined}
          />
        ) : (
          <Profile p={q.data} siteId={siteId} tz={tz} currency={currency} />
        )}
      </SheetContent>
    </Sheet>
  )
}

function Profile({
  p,
  siteId,
  tz,
  currency,
}: {
  p: ProfileSummary
  siteId: number
  tz: string
  currency: string
}) {
  const facts: [string, string, string?][] = [
    [t('Visits'), String(p.visit_count)],
    [t('Actions'), String(p.actions)],
    [t('Total time'), formatDuration(p.duration)],
    [t('First seen'), shortDay(p.first_seen, tz), fullTime(p.first_seen, tz)],
    [t('Last seen'), shortDay(p.last_seen, tz), fullTime(p.last_seen, tz)],
  ]
  if (p.orders) facts.push([t('Orders'), `${p.orders} · ${money(p.order_revenue, currency)}`])
  if (p.goal_revenue != null) facts.push([t('Goal revenue'), money(p.goal_revenue, currency)])
  return (
    <>
      <dl className="grid grid-cols-2 gap-x-4 gap-y-3 rounded-md border p-3 sm:grid-cols-3">
        {facts.map(([k, v, title]) => (
          <div key={k} className="min-w-0">
            <dt className="text-caption text-fg-muted">{k}</dt>
            <dd className="text-body font-medium text-fg tabular-nums" title={title}>
              {v}
            </dd>
          </div>
        ))}
      </dl>
      <Facts
        title={t('Devices')}
        items={p.devices.map((d) => [deviceText(d) || t('Unknown device'), d.visits])}
      />
      <Facts title={t('Locations')} items={p.locations.map((l) => [placeText(l), l.visits])} />
      {p.goals.length > 0 && (
        <Facts title={t('Goals converted')} items={p.goals.map((g) => [g.name, g.conversions])} />
      )}
      <section aria-labelledby="visitor-visits" className="flex flex-col gap-1">
        <h3 id="visitor-visits" className="text-headline text-fg">
          {t('Visits, newest first')}
        </h3>
        {p.truncated && (
          <p className="text-caption text-fg-muted">
            {t('The latest 200 visits are shown and counted.')}
          </p>
        )}
        <ol aria-labelledby="visitor-visits" className="@container -mx-6 border-t">
          {p.visits.map((v) => (
            <VisitRow key={v.id} visit={v} siteId={siteId} tz={tz} currency={currency} />
          ))}
        </ol>
      </section>
    </>
  )
}

function Facts({ title, items }: { title: string; items: [string, number][] }) {
  return (
    <section className="flex flex-col gap-1">
      <h3 className="text-headline text-fg">{title}</h3>
      <ul className="flex flex-col text-callout text-fg-muted">
        {items.map(([label, n]) => (
          <li key={label} className="flex justify-between gap-3 py-0.5">
            <span className="min-w-0 truncate" title={label}>
              {label}
            </span>
            <span className="shrink-0 tabular-nums">{t('{count} visits', { count: n })}</span>
          </li>
        ))}
      </ul>
    </section>
  )
}

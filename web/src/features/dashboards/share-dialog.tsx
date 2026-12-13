import { useState } from 'react'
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
import { Field } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { formatDay, formatDayRange } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import {
  type Dashboard,
  type ShareCreated,
  type ShareFields,
  useCreateShare,
  useRevokeShare,
  useShares,
} from './dashboards-api'

type Period = NonNullable<ShareFields['period']>
export const SHARE_PERIODS: { value: Period; label: string }[] = [
  { value: 'today', label: t('Today') },
  { value: '7d', label: t('Last 7 days') },
  { value: '30d', label: t('Last 30 days') },
  { value: '90d', label: t('Last 90 days') },
  { value: 'month', label: t('This month') },
  { value: 'last-month', label: t('Last month') },
  { value: '12m', label: t('Last 12 months') },
  { value: 'custom', label: t('Fixed range') },
]
export const periodLabel = (p: string, from?: string, to?: string) =>
  p === 'custom' && from && to
    ? formatDayRange(from, to, { withYear: true })
    : (SHARE_PERIODS.find((x) => x.value === p)?.label ?? p)

/**
 * "Share publicly" (dashboards.md §7): frozen period, comparison and filters, expiry, embedding
 * allowlist; then the link and <iframe> snippet once, with the clear warning. Lists and revokes
 * existing links.
 */
export function ShareDialog({
  dashboard,
  siteId,
  open,
  onOpenChange,
  initial,
}: {
  dashboard: Dashboard
  siteId: number
  open: boolean
  onOpenChange: (o: boolean) => void
  /** The page's current state, to prefill the frozen options. */
  initial: {
    presetKey?: string
    from: string
    to: string
    compare: 'previous' | 'year' | 'off'
    f?: string
  }
}) {
  const shares = useShares(dashboard.id, open)
  const create = useCreateShare(dashboard.id)
  const revoke = useRevokeShare(dashboard.id)
  // The first-run default "Last 30 days incl. today" shares as the rolling "Last 30 days".
  const key = initial.presetKey === '30d-today' ? '30d' : initial.presetKey
  const preset = SHARE_PERIODS.some((p) => p.value === key && p.value !== 'custom')
  const [period, setPeriod] = useState<Period>(preset ? (key as Period) : 'custom')
  const [compare, setCompare] = useState(initial.compare)
  const [withFilter, setWithFilter] = useState(Boolean(initial.f))
  const [expires, setExpires] = useState('90')
  const [embed, setEmbed] = useState(false)
  const [origins, setOrigins] = useState('')
  const [created, setCreated] = useState<ShareCreated>()
  const url = created
    ? created.url.startsWith('/')
      ? `${window.location.origin}${created.url}`
      : created.url
    : ''

  async function submit() {
    try {
      const res = await create.mutateAsync({
        site_id: siteId,
        period,
        ...(period === 'custom' ? { from: initial.from, to: initial.to } : {}),
        compare,
        ...(withFilter && initial.f ? { filter: initial.f } : {}),
        expires_in_days: Number(expires),
        ...(embed
          ? {
              embed_origins: origins
                .split(/[\s,]+/)
                .map((o) => o.trim())
                .filter(Boolean),
            }
          : {}),
      })
      setCreated(res)
    } catch {
      // shown in the banner below
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        onOpenChange(o)
        if (!o) setCreated(undefined)
      }}
    >
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{t('Share “{name}” publicly', { name: dashboard.name })}</DialogTitle>
          <DialogDescription>
            {t(
              'A read-only page anyone with the link can open without signing in. It shows totals and top lists only, never single visitors.',
            )}
          </DialogDescription>
        </DialogHeader>
        {created ? (
          <div className="flex flex-col gap-4">
            <Banner tone="warning">
              {t(
                "Anyone with this link can see this dashboard. adnek keeps only a fingerprint of it, so copy it now: you can't view it again, only revoke it.",
              )}
            </Banner>
            <Field label={t('Public link')}>
              <CodeBlock code={url} label={t('Copy link')} />
            </Field>
            {(created.share.embed_origins ?? []).length > 0 && (
              <Field
                label={t('Embed code')}
                helper={t('Works on {embed_origins} only.', {
                  embed_origins: created.share.embed_origins.join(', '),
                })}
              >
                <CodeBlock
                  label={t('Copy embed code')}
                  code={`<iframe src="${url}" title="${dashboard.name.replace(/"/g, '&quot;')}" width="100%" height="800" style="border:0" loading="lazy" referrerpolicy="no-referrer"></iframe>`}
                />
              </Field>
            )}
            <DialogFooter>
              <Button variant="secondary" onClick={() => setCreated(undefined)}>
                {t('Create another')}
              </Button>
              <Button variant="primary" onClick={() => onOpenChange(false)}>
                {t('Done')}
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault()
              void submit()
            }}
          >
            <div className="grid gap-4 md:grid-cols-2">
              <Field
                label={t('Period')}
                helper={
                  period === 'custom'
                    ? formatDayRange(initial.from, initial.to, { withYear: true })
                    : t('Rolls forward every day, in the time zone of the reports.')
                }
              >
                <Select
                  value={period}
                  onValueChange={(v) => setPeriod(v as Period)}
                  options={SHARE_PERIODS}
                />
              </Field>
              <Field label={t('Link expires')}>
                <Select
                  value={expires}
                  onValueChange={setExpires}
                  options={[
                    { value: '7', label: t('In 7 days') },
                    { value: '30', label: t('In 30 days') },
                    { value: '90', label: t('In 90 days') },
                    { value: '365', label: t('In 1 year') },
                    { value: '0', label: t('Never') },
                  ]}
                />
              </Field>
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-headline text-fg">{t('Compare with')}</span>
              <SegmentedControl
                label={t('Compare with')}
                value={compare}
                onValueChange={setCompare}
                options={[
                  { value: 'previous', label: t('Previous period') },
                  { value: 'year', label: t('Last year') },
                  { value: 'off', label: t('Off') },
                ]}
              />
            </div>
            {initial.f && (
              <label className="flex items-start gap-2 text-body text-fg">
                <input
                  type="checkbox"
                  checked={withFilter}
                  onChange={(e) => setWithFilter(e.target.checked)}
                  className="mt-1 size-4 accent-(--primary)"
                />
                <span>
                  {tr('Apply the current filters{span}', {
                    span: (
                      <span className="block font-mono text-callout break-all text-fg-muted">
                        {initial.f}
                      </span>
                    ),
                  })}
                </span>
              </label>
            )}
            <label className="flex items-start gap-2 text-body text-fg">
              <input
                type="checkbox"
                checked={embed}
                onChange={(e) => setEmbed(e.target.checked)}
                className="mt-1 size-4 accent-(--primary)"
              />
              <span>
                {tr('Allow embedding on other websites{span}', {
                  span: (
                    <span className="block text-callout text-fg-muted">
                      {t('Only the websites you list may show it in an iframe.')}
                    </span>
                  ),
                })}
              </span>
            </label>
            {embed && (
              <Field
                label={t('Allowed websites')}
                helper={t(
                  'One origin per line, e.g. https://example.com or https://*.example.com (max 10).',
                )}
              >
                <textarea
                  value={origins}
                  onChange={(e) => setOrigins(e.target.value)}
                  rows={3}
                  required
                  className="w-full rounded-md border border-border-input bg-card px-2.5 py-2 font-mono text-callout text-fg focus-visible:border-ring"
                />
              </Field>
            )}
            {create.isError && <Banner tone="danger">{create.error.message}</Banner>}
            <DialogFooter>
              <Button variant="secondary" type="button" onClick={() => onOpenChange(false)}>
                {t('Cancel')}
              </Button>
              <Button variant="primary" type="submit" disabled={create.isPending}>
                {create.isPending ? t('Creating…') : t('Create link')}
              </Button>
            </DialogFooter>
          </form>
        )}
        {(shares.data?.length ?? 0) > 0 && (
          <section aria-labelledby="share-links" className="flex flex-col gap-2 border-t pt-4">
            <h3 id="share-links" className="text-headline text-fg">
              {t('Active links')}
            </h3>
            <ul className="flex flex-col divide-y rounded-md border">
              {shares.data?.map((s) => {
                const expired = s.expires_at && Date.parse(s.expires_at) < Date.now()
                return (
                  <li key={s.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
                    <span className="font-mono text-callout text-fg">…{s.hint}</span>
                    <span className="min-w-0 flex-1 text-callout text-fg-muted">
                      {periodLabel(s.period, s.from, s.to)}
                      {s.filter ? t(' · filtered') : ''}
                      {s.embed_origins.length ? t(' · embeddable') : ''}{' '}
                      {t('· created {day}', { day: formatDay(s.created_at.slice(0, 10)) })}
                      {expired
                        ? t(' · expired')
                        : s.expires_at
                          ? t(' · expires {day}', { day: formatDay(s.expires_at.slice(0, 10)) })
                          : t(' · never expires')}
                    </span>
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={revoke.isPending}
                      onClick={async () => {
                        try {
                          await revoke.mutateAsync(s.id)
                          toast({ title: t('Link revoked'), tone: 'success' })
                        } catch (e) {
                          toast({
                            title: t("Couldn't revoke the link"),
                            description: e instanceof Error ? e.message : undefined,
                            tone: 'error',
                          })
                        }
                      }}
                    >
                      {t('Revoke')}
                    </Button>
                  </li>
                )
              })}
            </ul>
          </section>
        )}
      </DialogContent>
    </Dialog>
  )
}

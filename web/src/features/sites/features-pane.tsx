import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Fragment, useState } from 'react'
import { Aside, FormPage, Group, Row, Value } from '@/components/settings/page'
import { Select } from '@/components/ui/select'
import { SwitchRow } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { usePrivacy } from '@/features/privacy/privacy-api'
import { useCurrentSite } from '@/features/settings/panes'
import { api, type Query, type Site, toRecords, unwrap, useSiteDetail } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { periods, ymd } from '@/lib/dates'
import { FEATURES, type FeatureDef, type FeatureId } from '@/lib/features'
import { formatWholePercent } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { useMayManage } from './site-general-pane'
import { useUpdateSite } from './sites-api'

/**
 * Data that shows a switched-off module is in use: one query over the
 * last 30 days. Never switches anything on by itself.
 */
const SIGNALS: { module: FeatureId; metric: string; found: (count: number) => string }[] = [
  {
    module: 'ecommerce',
    metric: 'orders',
    found: (count) => t('{count} orders in the last 30 days — turn it on?', { count }),
  },
  {
    module: 'internal_search',
    metric: 'searches',
    found: (count) => t('{count} internal searches in the last 30 days — turn it on?', { count }),
  },
  {
    module: 'content',
    metric: 'content_impressions',
    found: (count) => t('{count} content views in the last 30 days — turn it on?', { count }),
  },
  {
    module: 'performance',
    metric: 'vitals_samples',
    found: (count) => t('{count} page loads in the last 30 days — turn it on?', { count }),
  },
  {
    module: 'errors',
    metric: 'exceptions',
    found: (count) => t('{count} errors in the last 30 days — turn it on?', { count }),
  },
]

/**
 * Site › Features: one switch per feature module,
 * commit-per-control with Undo; a quiet suggestion where data shows up for a module
 * that is off. Aside: what is always on.
 */
export function FeaturesPane() {
  const current = useCurrentSite()
  const site = useSiteDetail(current?.id).data ?? current
  // No website or app: the settings shell shows the shared state instead.
  if (!site) return null
  return <FeaturesEditor key={site.id} site={site} />
}

function FeaturesEditor({ site }: { site: Site }) {
  // A group has no snippet to update.
  const group = site.kind === 'group'
  const canManage = useMayManage('sites:manage')
  // Recordings need consent; a cookieless website ignores it, so switching them on alone records nothing.
  const cookieless =
    usePrivacy(site.kind === 'website' ? site.id : undefined).data?.consent_mode === 'cookieless'
  const save = useUpdateSite(site.id)
  const [message, setMessage] = useState('')
  const pending = save.isPending ? save.variables?.features : undefined
  const on = new Set<string>(pending ?? site.features)
  const last30 = periods(30, ymd(new Date(), site.timezone || 'UTC')).current
  // Apps report their exceptions under App › Crashes, so they get no Errors suggestion.
  const offSignals = SIGNALS.filter(
    (s) => !on.has(s.module) && !(s.module === 'errors' && site.kind === 'app'),
  )
  const q: Query = {
    site_ids: [site.id],
    timezone: site.timezone || 'UTC',
    ...last30,
    metrics: offSignals.map((s) => s.metric),
  }
  const stats = useQuery({
    queryKey: keys.query(q),
    queryFn: () => unwrap(api.POST('/api/v1/query', { body: q })),
    enabled: canManage && offSignals.length > 0,
    staleTime: 10 * 60_000,
  })
  const counts = stats.data ? toRecords(stats.data)[0] : undefined

  function commit(m: FeatureDef, v: boolean, undo = false) {
    const next = FEATURES.filter((x) => (x.id === m.id ? v : on.has(x.id))).map((x) => x.id)
    save.mutate(
      { features: next },
      {
        onSuccess: () => {
          const done = undo
            ? t('Change undone')
            : v
              ? t('{name} on', { name: m.label })
              : t('{name} off', { name: m.label })
          setMessage(done)
          toast({
            title: done,
            description: undo
              ? undefined
              : m.snippet && !group
                ? t('Update the snippet on your website to apply it.')
                : v
                  ? undefined
                  : t('Its data is still collected.'),
            tone: 'success',
            action: undo ? undefined : { label: t('Undo'), onClick: () => commit(m, !v, true) },
          })
        },
        onError: (e) => {
          setMessage(t('Couldn’t save: {message}', { message: e.message }))
          toast({
            title: t('Couldn’t change {label}', { label: m.label }),
            description: e.message,
            tone: 'error',
          })
        },
      },
    )
  }

  return (
    <FormPage
      title={t('Features')}
      lede={t(
        'What {name} shows. Data is collected either way, so turning a feature on later shows its history.',
        { name: site.name },
      )}
      aside={
        <Aside title={t('Always on')}>
          <p className="text-callout text-fg-muted">
            {t(
              'Overview, Realtime, Dashboards, Pages, Sources, Locations, Devices, Events, Goals, Explorer, export, Privacy and GDPR tools.',
            )}
          </p>
          <p className="text-callout text-fg-muted">
            {t(
              'Custom dimensions appear once one is defined; User IDs once they are on in Privacy.',
            )}
          </p>
        </Aside>
      }
    >
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      <Group
        title={t('Optional reports')}
        footer={
          group
            ? undefined
            : tr('Features marked “snippet” change the tracking code: {link} after a change.', {
                link: (
                  <Link to="/settings/$pane" params={{ pane: 'tracking' }} className="link">
                    {t('copy it again')}
                  </Link>
                ),
              })
        }
      >
        {FEATURES.map((m) => {
          const signal = offSignals.find((s) => s.module === m.id)
          const n = signal && counts ? Number(counts[signal.metric] ?? 0) : 0
          const description = (
            <>
              {m.description}
              {m.snippet && !group && <span className="text-fg-subtle"> {t('· snippet')}</span>}
              {m.id === 'recordings' && cookieless && (
                <span className="block text-fg">
                  {t(
                    'Nothing is recorded: the consent mode is “Cookieless only”, which ignores consent, and recordings need consent. Choose another consent mode under Privacy to record.',
                  )}
                </span>
              )}
              {signal && n > 0 && <span className="block text-fg">{signal.found(n)}</span>}
            </>
          )
          const row = canManage ? (
            <SwitchRow
              key={m.id}
              id={`module-${m.id}`}
              label={m.label}
              description={description}
              checked={on.has(m.id)}
              onChange={(v) => commit(m, v)}
            />
          ) : (
            <Row key={m.id} label={m.label} description={description}>
              <Value>{on.has(m.id) ? t('On') : t('Off')}</Value>
            </Row>
          )
          return m.id === 'heatmaps' && on.has(m.id) && !group && site.kind !== 'app' ? (
            <Fragment key={m.id}>
              {row}
              <HeatmapSampleRow site={site} canManage={canManage} />
            </Fragment>
          ) : (
            row
          )
        })}
      </Group>
    </FormPage>
  )
}

/** Percent choices for the heatmap sample (the API takes 1-100). */
const SAMPLES = [1, 5, 10, 25, 50, 100]

/** Under the Heatmaps switch: the share of page loads that record heatmap data (data-heatmaps). */
function HeatmapSampleRow({ site, canManage }: { site: Site; canManage: boolean }) {
  const save = useUpdateSite(site.id)
  const value =
    (save.isPending ? save.variables?.heatmap_sample : undefined) ?? site.heatmap_sample ?? 10
  return (
    <Row
      label={t('Sampled page loads')}
      description={t(
        'Share of page loads that record heatmap data. More shows detail sooner, fewer keeps requests down.',
      )}
      htmlFor={canManage ? 'heatmap-sample' : undefined}
    >
      {canManage ? (
        <Select
          id="heatmap-sample"
          value={String(value)}
          onValueChange={(v) =>
            save.mutate(
              { heatmap_sample: Number(v) },
              {
                onSuccess: () =>
                  toast({
                    title: t('Heatmap sample set to {percent}', {
                      percent: formatWholePercent(Number(v) / 100),
                    }),
                    description: t('Update the snippet on your website to apply it.'),
                    tone: 'success',
                  }),
                onError: (e) =>
                  toast({
                    title: t('Couldn’t save: {message}', { message: e.message }),
                    tone: 'error',
                  }),
              },
            )
          }
          options={SAMPLES.map((n) => ({ value: String(n), label: formatWholePercent(n / 100) }))}
        />
      ) : (
        <Value>{formatWholePercent(value / 100)}</Value>
      )}
    </Row>
  )
}

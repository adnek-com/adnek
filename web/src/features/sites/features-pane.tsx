import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { Aside, FormPage, Group, Row, Value } from '@/components/settings/page'
import { EmptyState } from '@/components/ui/empty-state'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { SwitchRow } from '@/features/iam/common'
import { useCurrentSite } from '@/features/settings/panes'
import { api, type Query, type Site, toRecords, unwrap, useSiteDetail } from '@/lib/api/client'
import { periods, ymd } from '@/lib/dates'
import { formatCount } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { MODULES, type ModuleDef, type ModuleId, PROFILES, profileOf } from '@/lib/modules'
import { useMayManage } from './site-general-pane'
import { useUpdateSite } from './sites-api'

/**
 * Data that shows a switched-off module is in use: one query over the
 * last 30 days. Never switches anything on by itself.
 */
const SIGNALS: { module: ModuleId; metric: string; noun: [string, string] }[] = [
  { module: 'ecommerce', metric: 'orders', noun: ['order', 'orders'] },
  { module: 'search', metric: 'searches', noun: [t('site search'), t('site searches')] },
  {
    module: 'content',
    metric: 'content_impressions',
    noun: [t('content view'), t('content views')],
  },
  { module: 'performance', metric: 'vitals_samples', noun: [t('page load'), t('page loads')] },
]

/**
 * Site › Features: one switch per feature module,
 * commit-per-control with Undo; the site type; a quiet suggestion where data shows up for a module
 * that is off. Aside: what is always on.
 */
export function FeaturesPane() {
  const current = useCurrentSite()
  const site = useSiteDetail(current?.id).data ?? current
  if (!site || site.rollup) {
    return (
      <FormPage title={t('Features')}>
        <EmptyState
          size="page"
          title={site ? t('Roll-ups have no features of their own') : t('No sites yet')}
        />
      </FormPage>
    )
  }
  return <FeaturesEditor key={site.id} site={site} />
}

function FeaturesEditor({ site }: { site: Site }) {
  const canManage = useMayManage('sites:manage')
  const save = useUpdateSite(site.id)
  const [message, setMessage] = useState('')
  const pending = save.isPending ? save.variables?.modules : undefined
  const on = new Set<string>(pending ?? site.modules ?? [])
  const last30 = periods(30, ymd(new Date(), site.timezone || 'UTC')).current
  const offSignals = SIGNALS.filter((s) => !on.has(s.module))
  const q: Query = {
    site_ids: [site.id],
    timezone: site.timezone || 'UTC',
    ...last30,
    metrics: offSignals.map((s) => s.metric),
  }
  const stats = useQuery({
    queryKey: ['query', q],
    queryFn: () => unwrap(api.POST('/api/v1/query', { body: q })),
    enabled: canManage && offSignals.length > 0,
    staleTime: 10 * 60_000,
  })
  const counts = stats.data ? toRecords(stats.data)[0] : undefined

  function commit(m: ModuleDef, v: boolean, undo = false) {
    const next = MODULES.filter((x) => (x.id === m.id ? v : on.has(x.id))).map((x) => x.id)
    save.mutate(
      { modules: next },
      {
        onSuccess: () => {
          const done = undo ? t('Change undone') : `${m.label} ${v ? 'on' : 'off'}`
          setMessage(done)
          toast({
            title: done,
            description: undo
              ? undefined
              : m.snippet
                ? t('Update the snippet on your site to apply it.')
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

  const profile = profileOf(site)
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
        footer={tr('Features marked “snippet” change the tracking code: {link} after a change.', {
          link: (
            <Link
              to="/settings/$pane"
              params={{ pane: 'tracking' }}
              className="underline underline-offset-2"
            >
              {t('copy it again')}
            </Link>
          ),
        })}
      >
        {MODULES.map((m) => {
          const signal = offSignals.find((s) => s.module === m.id)
          const n = signal && counts ? Number(counts[signal.metric] ?? 0) : 0
          const description = (
            <>
              {m.description}
              {m.snippet && <span className="text-fg-subtle"> {t('· snippet')}</span>}
              {signal && n > 0 && (
                <span className="block text-fg">
                  {formatCount(n)} {n === 1 ? signal.noun[0] : signal.noun[1]}{' '}
                  {t('in the last 30 days — turn it on?')}
                </span>
              )}
            </>
          )
          return canManage ? (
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
        })}
      </Group>
      <Group title={t('Site type')}>
        <Row
          label={t('Kind of site')}
          htmlFor="site-profile"
          description={t(
            'Chosen when the site was added. Sets which navigation groups start open; the features above stay as they are.',
          )}
        >
          {canManage ? (
            <Select
              id="site-profile"
              value={profile.id}
              onValueChange={(v) =>
                save.mutate(
                  { profile: v as Site['profile'] },
                  {
                    onSuccess: () => toast({ title: t('Site type saved'), tone: 'success' }),
                    onError: (e) =>
                      toast({ title: t('Couldn’t save'), description: e.message, tone: 'error' }),
                  },
                )
              }
              options={PROFILES.map((p) => ({ value: p.id, label: p.label }))}
              className="w-56"
            />
          ) : (
            <Value>{profile.label}</Value>
          )}
        </Row>
      </Group>
    </FormPage>
  )
}

import { Link, useSearch } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid } from '@/components/ui/card-grid'
import { DataTable } from '@/components/ui/data-table'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import type { Site } from '@/lib/api/client'
import type { Period } from '@/lib/dates'
import { formatCount, formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useGroupFunnels } from '../funnels/group-funnels-api'
import { honestLabel, type SiteGroup, useGroupJourneys, useSiteGroups } from './groups-api'
import { type MapText, NetworkMap } from './site-network'
import type { NetEdge, NetNode } from './site-network-model'

const people = (n: number) => t('{count} people', { count: n })

/** The map's wording for person flows: edges are people, nodes are a site's visitors. */
const personText: MapText = {
  edge: (nodes, e) => {
    const name = (id: number) => nodes.find((n) => n.site_id === id)?.name ?? t('Other websites')
    return e.outlinks === 1
      ? t('{name} → {name2}: {people}, {outlinks} step.', {
          name: name(e.from),
          name2: name(e.to),
          people: people(e.visits),
          outlinks: formatCount(e.outlinks),
        })
      : t('{name} → {name2}: {people}, {outlinks} steps.', {
          name: name(e.from),
          name2: name(e.to),
          people: people(e.visits),
          outlinks: formatCount(e.outlinks),
        })
  },
  node: (n, arrivals) =>
    t('{name}: {visits} visitors, {value}.', {
      name: n.name,
      visits: formatCount(n.visits),
      value: arrivals
        ? t('{people} came from your other websites', { people: people(arrivals) })
        : t('none came from your other websites'),
    }),
  value: (n) => t('{count} visitors', { count: formatCount(n.visits, 'compact') }),
}

/**
 * All sites › one section per site group whose sites the user can
 * all read: people across the group, person flows on the level-1 map, assisted conversions.
 */
export function SiteGroupsJourneys({
  sites,
  period,
  timezone,
}: {
  sites: Site[]
  period?: Period
  timezone: string
}) {
  const groups = useSiteGroups(sites[0]?.org_id)
  const readable = (groups.data ?? []).filter((g) =>
    g.site_ids.every((id) => sites.some((s) => s.id === id)),
  )
  return (
    <>
      {readable.map((g) => (
        <GroupJourneys key={g.id} group={g} sites={sites} period={period} timezone={timezone} />
      ))}
    </>
  )
}

function GroupJourneys({
  group,
  sites,
  period,
  timezone,
}: {
  group: SiteGroup
  sites: Site[]
  period?: Period
  timezone: string
}) {
  const j = useGroupJourneys(group.id, period, timezone)
  const funnels = useGroupFunnels(group.id)
  const search = useSearch({ strict: false })
  const [view, setView] = useState<'map' | 'table'>('map')
  const name = (id: number) => sites.find((s) => s.id === id)?.name ?? `Site ${id}`
  const d = j.data
  const nodes: NetNode[] = (d?.sites ?? []).map((s) => ({
    site_id: s.site_id,
    name: name(s.site_id),
    domain: '',
    visits: s.visitors,
    conversions: s.conversions,
  }))
  // Person flows on the level-1 map: visits = people, outlinks carries the steps for the status line.
  const edges: NetEdge[] = (d?.flows ?? []).map((f) => ({
    from: f.from,
    to: f.to,
    visits: f.people,
    conversions: 0,
    outlinks: f.steps,
  }))
  const titleId = `group-${group.id}-title`
  const loading = j.isPending
  return (
    <section aria-labelledby={titleId} className="mt-8 flex flex-col gap-3">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 id={titleId} className="text-title2 text-fg">
          {t('{name}: journeys across sites', { name: group.name })}
        </h2>
        <p className="text-callout text-fg-muted">
          {honestLabel(group.sharing)}
          {funnels.isSuccess && (
            <>
              <span aria-hidden="true"> · </span>
              <Link
                to="/groups/$groupId/funnels"
                params={{ groupId: String(group.id) }}
                search={search as never}
                className="hit-area inline-flex items-center gap-0.5 rounded-sm font-medium text-fg hover:underline"
              >
                {t('Funnels · {count}', {
                  count: funnels.data.length || t('None yet'),
                })}
                <ChevronRight aria-hidden="true" className="size-3.5" />
              </Link>
            </>
          )}
        </p>
      </div>
      <KpiStrip pressable={false} label={t('{name}, people across sites', { name: group.name })}>
        <KpiItem
          label={t('People')}
          value={formatCount(d?.people)}
          comparisonLabel=""
          loading={loading}
          description={t('Distinct visitors over all sites of the group, each counted once.')}
        />
        <KpiItem
          label={t('Site visitors')}
          value={formatCount(d?.site_visitors)}
          comparisonLabel=""
          loading={loading}
          description={t('Visitors per site added up: a person on two sites counts twice.')}
        />
        <KpiItem
          label={t('On 2+ sites')}
          value={formatCount(d?.multi_site)}
          comparisonLabel=""
          loading={loading}
          description={t('People seen on at least two sites of the group in this period.')}
        />
        <KpiItem
          label={t('Assisted conversions')}
          value={formatCount(d?.sites.reduce((n, s) => n + s.assisted, 0))}
          comparisonLabel=""
          loading={loading}
          description={t(
            'Converting visits on one site that followed a visit to another site of the group.',
          )}
        />
      </KpiStrip>
      <CardGrid layout="6-6">
        <Card>
          <CardHeader>
            <CardTitle as="h3">{t('Journeys between the sites')}</CardTitle>
            <SegmentedControl
              label={t('Show as')}
              value={view}
              onValueChange={setView}
              options={[
                { value: 'map', label: t('Map') },
                { value: 'table', label: t('Table') },
              ]}
            />
          </CardHeader>
          <CardContent className="flex flex-1 flex-col">
            {loading ? (
              <Skeleton className="h-64 rounded-md" />
            ) : j.isError ? (
              <p className="text-callout text-fg-muted">{t('The journeys couldn’t load.')}</p>
            ) : edges.length === 0 ? (
              <p className="text-callout text-fg-muted">
                {t('Nobody moved between these sites in this period.')}
              </p>
            ) : view === 'map' ? (
              <NetworkMap nodes={nodes} edges={edges} text={personText} />
            ) : (
              <DataTable
                caption={t('People who went from one site to another')}
                rows={edges.map((e) => ({ ...e, id: `${e.from}>${e.to}` }))}
                rowId={(r) => r.id}
                listRow={{
                  secondary: (r) => `→ ${name(r.to)}`,
                  trailing: (r) => formatCount(r.visits),
                }}
                sort={{ id: 'people', desc: true }}
                columns={[
                  { id: 'from', header: t('From'), kind: 'dimension', value: (r) => name(r.from) },
                  { id: 'to', header: t('To'), kind: 'dimension', value: (r) => name(r.to) },
                  {
                    id: 'people',
                    header: t('People'),
                    kind: 'metric',
                    value: (r) => r.visits,
                    render: (r) => formatCount(r.visits),
                  },
                  {
                    id: 'steps',
                    header: t('Steps'),
                    kind: 'metric',
                    value: (r) => r.outlinks,
                    render: (r) => formatCount(r.outlinks),
                  },
                ]}
              />
            )}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle as="h3">{t('Assisted conversions')}</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-1 flex-col gap-2">
            {loading ? (
              <Skeleton className="h-64 rounded-md" />
            ) : !d || d.assists.length === 0 ? (
              <p className="text-callout text-fg-muted">
                {t(
                  'No conversion on one site followed a visit to another within {window_days} days.',
                  { window_days: d?.window_days ?? 7 },
                )}
              </p>
            ) : (
              <>
                <DataTable
                  caption={t('Conversions on one site whose visitor visited another site before')}
                  rows={d.assists.map((a) => ({ ...a, id: `${a.from}>${a.to}` }))}
                  rowId={(r) => r.id}
                  listRow={{
                    secondary: (r) => `→ ${name(r.to)}`,
                    trailing: (r) => formatCount(r.conversions),
                  }}
                  sort={{ id: 'conversions', desc: true }}
                  columns={[
                    {
                      id: 'from',
                      header: t('Visited first'),
                      kind: 'dimension',
                      value: (r) => name(r.from),
                    },
                    {
                      id: 'to',
                      header: t('Converted on'),
                      kind: 'dimension',
                      value: (r) => name(r.to),
                    },
                    {
                      id: 'conversions',
                      header: t('Conversions'),
                      kind: 'metric',
                      value: (r) => r.conversions,
                      render: (r) => formatCount(r.conversions),
                    },
                    {
                      id: 'share',
                      header: t('Share|portion'),
                      kind: 'metric',
                      className: 'max-md:hidden',
                      value: (r) => share(d, r.to, r.conversions),
                      render: (r) => formatPercent(share(d, r.to, r.conversions)),
                    },
                  ]}
                />
                <p className="text-callout text-fg-muted">
                  {t(
                    'Share: of the converting visits on that site. Visits up to {window_days} days before count.',
                    { window_days: d.window_days },
                  )}
                </p>
              </>
            )}
          </CardContent>
        </Card>
      </CardGrid>
    </section>
  )
}

function share(
  d: { sites: { site_id: number; conversions: number }[] },
  site: number,
  n: number,
): number {
  const total = d.sites.find((s) => s.site_id === site)?.conversions ?? 0
  return total > 0 ? n / total : 0
}

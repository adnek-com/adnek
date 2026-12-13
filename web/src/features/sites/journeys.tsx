import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid } from '@/components/ui/card-grid'
import { DataTable } from '@/components/ui/data-table'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { honestLabel, useJourneys, useOrgDetail } from '@/features/privacy/cross-site-api'
import { type Site, useSites } from '@/lib/api/client'
import type { Period } from '@/lib/dates'
import { formatCount, formatPercent } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { type MapText, NetworkMap } from './site-network'
import type { NetEdge, NetNode } from './site-network-model'

const people = (n: number) => t('{count} people', { count: n })

/** The map's wording for person flows: edges are people, nodes are visitors of one website or app. */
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
 * A group's Overview (and All websites and apps): people across its websites and apps, their
 * journeys between them on the level-1 map and assisted conversions (GET /journeys). With
 * "Recognize visitors across websites and apps" off, one muted line says so.
 */
export function Journeys({
  site,
  period,
  timezone,
}: {
  site: Site
  period?: Period
  timezone: string
}) {
  const j = useJourneys(site.id, period, timezone)
  const sharing = useOrgDetail(site.org_id).data?.cross_site_visitors
  const sites = useSites().data ?? []
  const [view, setView] = useState<'map' | 'table'>('map')
  const name = (id: number) => sites.find((s) => s.id === id)?.name ?? `#${id}`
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
  const loading = j.isPending
  const caption =
    d && !d.cross_site
      ? tr('{link} is off, so each website and app counts its own visitors.', {
          link: (
            <Link
              to="/settings/$pane"
              params={{ pane: 'org-privacy' }}
              className="underline underline-offset-2"
            >
              {t('Recognize visitors across websites and apps')}
            </Link>
          ),
        })
      : sharing && honestLabel(sharing)
  if ((site.site_ids?.length ?? 0) < 2) return null
  return (
    <section aria-labelledby="journeys-title" className="mt-8 flex flex-col gap-3">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 id="journeys-title" className="text-title2 text-fg">
          {t('People across websites and apps')}
        </h2>
        {caption && <p className="text-callout text-fg-muted">{caption}</p>}
      </div>
      <KpiStrip pressable={false} label={t('People across websites and apps')}>
        <KpiItem
          label={t('People')}
          value={formatCount(d?.people)}
          comparisonLabel=""
          loading={loading}
          description={t(
            'Distinct visitors over all websites and apps of the group, each counted once.',
          )}
        />
        <KpiItem
          label={t('Summed visitors')}
          value={formatCount(d?.site_visitors)}
          comparisonLabel=""
          loading={loading}
          description={t(
            'Visitors of each website and app added up: a person on two counts twice.',
          )}
        />
        <KpiItem
          label={t('On two or more')}
          value={formatCount(d?.multi_site)}
          comparisonLabel=""
          loading={loading}
          description={t(
            'People seen on at least two websites or apps of the group in this period.',
          )}
        />
        <KpiItem
          label={t('Assisted conversions')}
          value={formatCount(d?.sites.reduce((n, s) => n + s.assisted, 0))}
          comparisonLabel=""
          loading={loading}
          description={t(
            'Converting visits that followed a visit to another website or app of the group.',
          )}
        />
      </KpiStrip>
      <CardGrid layout="6-6">
        <Card>
          <CardHeader>
            <CardTitle as="h3">{t('Journeys')}</CardTitle>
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
                {t('Nobody moved between these websites and apps in this period.')}
              </p>
            ) : view === 'map' ? (
              <NetworkMap nodes={nodes} edges={edges} text={personText} />
            ) : (
              <DataTable
                caption={t('People who went from one website or app to another')}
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
                  'No conversion followed a visit to another website or app within {window_days} days.',
                  { window_days: d?.window_days ?? 7 },
                )}
              </p>
            ) : (
              <>
                <DataTable
                  caption={t('Conversions whose visitor came from another website or app before')}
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
                    'Share: of the converting visits there. Visits up to {window_days} days before count.',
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

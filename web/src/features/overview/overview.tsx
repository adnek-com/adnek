import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Radio } from 'lucide-react'
import { useEffect } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { CodeBlock } from '@/components/ui/code-block'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { Stepper } from '@/components/ui/stepper'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { DebugHint, DropSummary } from '@/features/tracking/drops'
import { useSnippet } from '@/features/tracking/tracking-api'
import { api, toRecords, unwrap, useStats } from '@/lib/api/client'
import { OVERVIEW_CARDS, OVERVIEW_KPIS } from '@/lib/areas'
import { addDays } from '@/lib/dates'
import { isAppSite } from '@/lib/features'
import { t, tr } from '@/lib/i18n'
import { AppSetup } from '../app/app-setup'
import { BreakdownCard } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import { GroupSitesCard } from '../sites/group'
import { Journeys } from '../sites/journeys'
import { SiteNetwork } from '../sites/site-network'

/** §5.6 Overview: KPI strip → chart → 4 tabbed breakdown cards; setup panel for a site without data. */
export function Overview() {
  const { site, today, period, timezone } = useSite()
  // A site that never received data shows the setup step inline (§5.10), not empty charts. The site list
  // knows the first event, so the report starts at once; the 365-day probe only runs when it does not
  // (no data yet, or the activity lookup was unavailable).
  const app = isAppSite(site)
  // A group has no snippet of its own: it shows its (empty) reports, never the setup steps.
  const known = Boolean(site.first_event_at) || site.kind === 'group'
  const ever = useStats(
    known
      ? undefined
      : {
          site_ids: [site.id],
          timezone: site.timezone || 'UTC',
          from: addDays(today, -365),
          to: today,
          metrics: ['pageviews'],
        },
  )
  const hasData =
    known || (ever.data ? Number(toRecords(ever.data)[0]?.pageviews ?? 0) > 0 : undefined)
  return (
    <>
      <SiteToolbar title={t('Overview')} />
      {hasData === undefined && ever.isError ? (
        // §5.13.7: a failed probe is an error with a retry, never an endless skeleton (UX-02).
        <Card>
          <EmptyState
            error
            title={t("The Overview couldn't load.")}
            onRetry={() => ever.refetch()}
            details={ever.error.message}
          />
        </Card>
      ) : hasData === undefined ? (
        <Skeleton className="h-40 rounded-lg" />
      ) : hasData ? (
        <Stack>
          {/* §3 (SMB backlog 1): a shop sees revenue and orders first thing. */}
          {/* App sites: health and growth next to the traffic figures (mobile-apps-ui.md §2). */}
          <MetricsPanel
            kpis={[
              ...OVERVIEW_KPIS,
              ...(site.features.includes('ecommerce') ? ['revenue', 'orders'] : []),
              ...(app ? ['installs', 'crash_free_visitors'] : []),
            ]}
            // Eight in one row: short labels so none is cut (§2.5).
            labels={
              site.features.includes('ecommerce') || app
                ? {
                    views_per_visit: t('Views/visit'),
                    avg_visit_duration: t('Avg. duration'),
                    crash_free_visitors: t('Crash-free'),
                  }
                : undefined
            }
          />
          {/* a group's websites and apps side by side. */}
          {site.kind === 'group' && <GroupSitesCard />}
          {/* v3 §2.4: two `6-6` rows, equal heights, footers on one line. */}
          {[OVERVIEW_CARDS.slice(0, 2), OVERVIEW_CARDS.slice(2, 4)].map((row) => (
            <CardGrid key={row[0]?.area} layout="6-6">
              {row.map((c) => (
                <BreakdownCard key={c.area} {...c} />
              ))}
            </CardGrid>
          ))}
          {/* how a group's websites send visitors to each other, and the people across them. */}
          {site.kind === 'group' && (
            <>
              <SiteNetwork siteIds={site.site_ids ?? []} period={period} timezone={timezone} />
              <Journeys site={site} period={period} timezone={timezone} />
            </>
          )}
        </Stack>
      ) : (
        <WaitingForFirstEvent />
      )}
    </>
  )
}

function WaitingForFirstEvent() {
  const { site, today } = useSite()
  const queryClient = useQueryClient()
  const body = {
    site_ids: [site.id],
    timezone: site.timezone || 'UTC',
    from: today,
    to: today,
    metrics: ['pageviews'],
  }
  // Polls every 5 s; the first event re-runs every query, so the Overview replaces this panel.
  const live = useQuery({
    queryKey: ['first-event', body],
    queryFn: () => unwrap(api.POST('/api/v1/query', { body })),
    refetchInterval: 5000,
  })
  const arrived = live.data ? Number(toRecords(live.data)[0]?.pageviews ?? 0) > 0 : false
  useEffect(() => {
    if (!arrived) return
    queryClient.invalidateQueries({ queryKey: ['query'] })
    // first_event_at brings the scope group back (M1).
    queryClient.invalidateQueries({ queryKey: ['sites'] })
  }, [arrived, queryClient])
  const snippet = useSnippet(site.id) ?? ''
  // m5: `page` placement, left on the h1 edge, max 40rem.
  if (isAppSite(site))
    return (
      <Card className="w-full max-w-(--set-form)">
        <CardHeader>
          <CardTitle>{t('Waiting for the first screen view')}</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <Stepper steps={[t('Add app'), t('Install SDK'), t('First screen view')]} current={1} />
          <AppSetup site={site} />
          <p aria-live="polite" className="flex items-center gap-2 text-callout text-fg-muted">
            <Radio aria-hidden="true" className="size-4 motion-safe:animate-pulse-soft" />
            {t('Listening for events from {domain}… Start the app on a device or simulator.', {
              domain: site.domain,
            })}
          </p>
        </CardContent>
      </Card>
    )
  return (
    <Card className="w-full max-w-(--set-form)">
      <CardHeader>
        <CardTitle>{t('Waiting for the first pageview')}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <Stepper
          steps={[t('Add website'), t('Install snippet'), t('First pageview')]}
          current={1}
        />
        <p className="text-body text-fg-muted">
          {tr(
            'Add this snippet to the {head} of every page on {domain}. Cookieless by default. Check with your data protection officer whether your setup needs consent.',
            { head: <code className="font-mono">&lt;head&gt;</code>, domain: site.domain },
          )}
        </p>
        <CodeBlock code={snippet} label={t('Copy snippet')} />
        <p aria-live="polite" className="flex items-center gap-2 text-callout text-fg-muted">
          <Radio aria-hidden="true" className="size-4 motion-safe:animate-pulse-soft" />
          {t('Listening for events from {domain}… Open your website in another tab.', {
            domain: site.domain,
          })}
        </p>
        <DropSummary siteId={site.id} />
        <DebugHint domain={site.domain} />
      </CardContent>
    </Card>
  )
}

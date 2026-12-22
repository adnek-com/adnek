import { Link, useNavigate } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { toast } from '@/components/ui/toast'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { type Dashboard, useCreateDashboard, useDashboards, type Widget } from './dashboards-api'
import { overviewTemplate } from './widget-types'

/** /sites/:id/dashboards (dashboards.md §2, §9): the list, or the first-use empty state. */
export function DashboardsList() {
  const { site } = useSite()
  const list = useDashboards(site.id)
  const create = useCreateDashboard(site.id)
  const navigate = useNavigate()
  const [busy, setBusy] = useState(false)

  async function make(name: string, widgets: Widget[]) {
    setBusy(true)
    try {
      const d = await create.mutateAsync({ name, widgets, visibility: 'private' })
      navigate({
        to: '/sites/$siteId/dashboards/$dashboardId',
        params: { siteId: String(site.id), dashboardId: String(d.id) },
        search: (s) => s,
      })
    } catch (e) {
      toast({
        title: t("Couldn't create the dashboard"),
        description: (e as Error).message,
        tone: 'error',
      })
    } finally {
      setBusy(false)
    }
  }
  const untitled = () => {
    const names = new Set(list.data?.map((d) => d.name))
    let n = 1
    while (names.has(n === 1 ? t('Untitled dashboard') : t('Untitled dashboard {n}', { n }))) n++
    return n === 1 ? t('Untitled dashboard') : t('Untitled dashboard {n}', { n })
  }

  const rows = list.data ?? []
  const empty = list.isSuccess && rows.length === 0
  return (
    <>
      <SiteToolbar
        title={t('Dashboards')}
        // §2.3: the list has no scope of its own (widgets follow it inside a dashboard).
        scope={false}
        share={false}
        actions={
          <Button variant="primary" disabled={busy} onClick={() => make(untitled(), [])}>
            <Plus aria-hidden="true" />
            {t('New dashboard')}
          </Button>
        }
      />
      {empty ? (
        <EmptyState
          size="page"
          title={t('Build a page of the numbers you check most')}
          action={
            // B32: named after the site, so the breadcrumb never reads "Dashboards › Overview".
            <Button
              disabled={busy}
              onClick={() => make(t('{name} overview', { name: site.name }), overviewTemplate())}
            >
              {t('Start with Overview')}
            </Button>
          }
        >
          {t(
            'Key metrics, charts, top lists, a map and notes on one grid. Share it with your team or as a public link.',
          )}
        </EmptyState>
      ) : (
        // clip, not hidden: overflow:hidden makes the card the sticky header's scroller, so the
        // header sat --toolbar-h below its place and covered the rows (ui-review blocker).
        <Card className="overflow-clip">
          <DataTable<Dashboard>
            caption={t('Dashboards')}
            rows={rows}
            rowId={(d) => String(d.id)}
            loading={list.isPending}
            error={list.isError ? list.error.message : undefined}
            onRetry={() => list.refetch()}
            columns={[
              {
                id: 'name',
                header: t('Dashboard'),
                kind: 'dimension',
                value: (d) => d.name,
                render: (d) => (
                  <Link
                    to="/sites/$siteId/dashboards/$dashboardId"
                    params={{ siteId: String(site.id), dashboardId: String(d.id) }}
                    search={(s) => s}
                    className="font-medium text-fg hover:underline"
                  >
                    {d.name}
                  </Link>
                ),
              },
              {
                id: 'visibility',
                header: t('Visible to'),
                kind: 'dimension',
                value: (d) => d.visibility,
                render: (d) =>
                  `${d.visibility === 'org' ? t('Organization') : t('Only you')}${d.site_id === null ? ` · ${t('all websites and apps')}` : ''}`,
                className: '@max-3xl/table:hidden',
              },
              {
                id: 'widgets',
                header: t('Widgets'),
                kind: 'metric',
                value: (d) => d.widgets.length,
              },
              {
                id: 'updated',
                header: t('Updated'),
                kind: 'metric',
                value: (d) => d.updated_at,
                render: (d) => formatRelativeTime((Date.now() - Date.parse(d.updated_at)) / 1000),
                className: '@max-3xl/table:hidden',
              },
            ]}
          />
        </Card>
      )}
    </>
  )
}

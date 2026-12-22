import { useState } from 'react'
import type { Crumb } from '@/components/layout/toolbar'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { formatCount, formatDayRange, formatDuration, formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { toFraction } from '@/lib/metrics'
import { type FormField, type FormRow, useForms } from './forms-api'

/** API percentages (0-100, null without a base) as the fractions format.ts takes. */
const fraction = (p: unknown) => toFraction('percent', p)

export interface FormsSearch {
  form?: string
}

const count = <T,>(id: keyof T & string, header: string, hide = true): DataTableColumn<T> => ({
  id,
  header,
  kind: 'metric',
  value: (r) => Number(r[id] ?? 0),
  render: (r) => formatCount(Number(r[id] ?? 0)),
  className: hide ? '@max-3xl/table:hidden' : undefined,
})

const rate = <T,>(id: keyof T & string, header: string, hide = true): DataTableColumn<T> => ({
  id,
  header,
  kind: 'metric',
  value: (r) => Number(r[id] ?? -1),
  render: (r) => formatPercent(fraction(r[id] as number | null)),
  className: hide ? '@max-3xl/table:hidden' : undefined,
})

const seconds = <T,>(id: keyof T & string, header: string): DataTableColumn<T> => ({
  id,
  header,
  kind: 'metric',
  value: (r) => Number(r[id] ?? -1),
  render: (r) => formatDuration(r[id] as number | null),
  className: '@max-3xl/table:hidden',
})

/** Behavior › Forms: every form with its funnel figures; `form` opens one with its per-field funnel. */
export function FormsPage({ form }: FormsSearch) {
  return form ? <FormDetail key={form} form={form} /> : <FormsList />
}

function FormsList() {
  const { site, period, timezone, setSearch } = useSite()
  const q = useForms(site.id, period, timezone)
  const columns: DataTableColumn<FormRow>[] = [
    {
      id: 'form',
      header: t('Form'),
      kind: 'dimension',
      value: (r) => r.form,
      render: (r) => (
        <>
          <span>{r.form}</span>
          <span className="text-callout text-fg-subtle">{r.page}</span>
        </>
      ),
      title: (r) => r.form,
    },
    { ...count<FormRow>('views', t('Views'), false), emphasis: true },
    count('starters', t('Starters')),
    rate('start_rate', t('Start rate')),
    count('submissions', t('Submissions')),
    rate('conversion_rate', t('Conversion rate')),
    seconds('avg_seconds_to_submit', t('Time to submit')),
  ]
  return (
    <>
      <SiteToolbar title={t('Forms')} compare={false} filters={false} />
      <Card>
        <CardHeader>
          <CardTitle>{t('All forms')}</CardTitle>
        </CardHeader>
        <CardContent className="px-0 pb-0">
          <DataTable
            caption={t('Forms by views, {range}', {
              range: formatDayRange(period.from, period.to),
            })}
            rows={q.data?.forms ?? []}
            rowId={(r) => r.form}
            rowHeight="double"
            loading={q.isPending}
            error={q.isError ? q.error.message : undefined}
            onRetry={() => q.refetch()}
            columns={columns}
            chevron
            onRowActivate={(r) => setSearch({ form: r.form })}
            empty={
              <EmptyState title={t('No forms in this period')}>
                {t(
                  'A form counts once it comes into view on a page with the snippet’s data-forms attribute.',
                )}
              </EmptyState>
            }
          />
        </CardContent>
      </Card>
    </>
  )
}

function FormDetail({ form }: { form: string }) {
  const { site, period, timezone, search } = useSite()
  const q = useForms(site.id, period, timezone, form)
  const row = q.data?.forms[0]
  // Form order first: the funnel reads top to bottom.
  const [sort, setSort] = useState<SortState>({ id: 'field', desc: false })
  const back: Crumb = {
    label: t('Forms'),
    link: {
      to: '/sites/$siteId/forms',
      params: { siteId: String(site.id) },
      search: { ...search, form: undefined },
    },
  }
  const loading = q.isPending
  const columns: DataTableColumn<FormField>[] = [
    {
      id: 'field',
      header: t('Field'),
      kind: 'dimension',
      value: (r) => r.position,
      render: (r) => r.field,
      title: (r) => r.field,
    },
    // Phones: the share column already shows how many reached the field.
    { ...count<FormField>('reached', t('Reached')), emphasis: true },
    count('drop_offs', t('Drop-offs'), false),
    seconds('avg_seconds', t('Time in field')),
    seconds('avg_hesitation_seconds', t('Hesitation')),
    count('refocuses', t('Refocuses')),
    count('corrections', t('Corrections')),
    count('invalid', t('Invalid')),
  ]
  return (
    <>
      <SiteToolbar title={form} crumbs={[back, { label: form }]} compare={false} filters={false} />
      {!row && !loading && !q.isError ? (
        <EmptyState size="page" title={t('This form had no views in this period')}>
          {t('Pick another range, or go back to all forms.')}
        </EmptyState>
      ) : (
        <Stack>
          <KpiStrip pressable={false} label={t('Form')}>
            <KpiItem
              label={t('Views')}
              value={formatCount(row?.views ?? (loading ? undefined : 0), 'kpi')}
              comparisonLabel=""
              description={t('Page loads on which the form came into view.')}
              loading={loading}
            />
            <KpiItem
              label={t('Start rate')}
              value={formatPercent(fraction(row?.start_rate))}
              comparisonLabel=""
              description={t('Views on which a field was focused or changed.')}
              loading={loading}
            />
            <KpiItem
              label={t('Conversion rate')}
              value={formatPercent(fraction(row?.conversion_rate))}
              comparisonLabel=""
              description={t('Starts that ended in a submit.')}
              details={t(
                'An abandon is a start without a submit before the page was left or the form removed.',
              )}
              loading={loading}
            />
            <KpiItem
              label={t('Time to submit')}
              value={formatDuration(row?.avg_seconds_to_submit)}
              comparisonLabel=""
              description={t('Average time from the first field touched to the submit.')}
              loading={loading}
            />
          </KpiStrip>
          <Card>
            <CardHeader>
              <CardTitle>{t('Fields')}</CardTitle>
            </CardHeader>
            <CardContent className="px-0 pb-0">
              <DataTable
                caption={t('Fields of {form} in form order', { form })}
                rows={q.data?.fields ?? []}
                rowId={(r) => r.field}
                sort={sort}
                onSortChange={setSort}
                share={{ value: (r) => r.reached, total: row?.starters ?? 0 }}
                shareBase={t('starters')}
                steps
                loading={loading}
                error={q.isError ? q.error.message : undefined}
                onRetry={() => q.refetch()}
                columns={columns}
                empty={
                  <EmptyState title={t('No field was touched in this period')}>
                    {t('Fields show once a started form is submitted or left.')}
                  </EmptyState>
                }
                footnote={t(
                  'Reached: started forms that touched the field. A drop-off is an abandoned form whose last touched field this was. Values typed are never collected.',
                )}
              />
            </CardContent>
          </Card>
        </Stack>
      )}
    </>
  )
}

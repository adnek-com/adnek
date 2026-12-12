import { Download, FileText } from 'lucide-react'
import { MenuItem, MenuSeparator } from '@/components/ui/menu'
import { dismissToast, toast } from '@/components/ui/toast'
import { api, type Query, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'

/** distribution.md §2: server exports of a report's own query, and its print PDF. */

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type PdfRequest = Json<paths['/api/v1/sites/{id}/report.pdf']['post']['requestBody']>
export type PdfBlock = PdfRequest['blocks'][number]
export type ExportFormat = 'csv' | 'tsv' | 'xlsx'

/** What a page hands its Share menu: the main table's query (all rows) and/or a PDF of the page. */
export interface PageExport {
  /** File name without extension, e.g. `adnek-example.com-pages-2026-11-01-2026-11-30`. */
  name: string
  query?: Query
  pdf?: { siteId: number; request: () => PdfRequest }
}

function save(blob: Blob, name: string) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 0)
}

/** Downloads the server export of q (limit and totals are the server's: every row up to 10,000). */
export async function downloadQuery(q: Query, format: ExportFormat, name: string) {
  const { limit: _l, totals: _t, ...body } = q
  let truncated = false
  const blob = await unwrap(
    api
      .POST('/api/v1/query/export', {
        params: { query: { format, name } },
        body,
        parseAs: 'blob',
      })
      .then((r) => {
        truncated = r.response.headers.get('X-adnek-Truncated') === 'true'
        return r
      }),
  )
  save(blob as Blob, `${name}.${format}`)
  if (truncated) {
    toast({
      title: t('Export cut at 10,000 rows'),
      description: t('Narrow the date range or add a filter to export the rest.'),
      tone: 'info',
    })
  }
}

export async function downloadPdf(siteId: number, request: PdfRequest, name: string) {
  const blob = await unwrap(
    api.POST('/api/v1/sites/{id}/report.pdf', {
      params: { path: { id: siteId } },
      body: request,
      parseAs: 'blob',
    }),
  )
  save(blob as Blob, `${name}.pdf`)
}

/** A safe file name stem: letters, digits, dot, dash. */
export function fileStem(...parts: string[]): string {
  return parts
    .join('-')
    .replace(/[^A-Za-z0-9.]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .toLowerCase()
}

const FORMATS: { format: ExportFormat; label: string }[] = [
  { format: 'csv', label: t('Download CSV') },
  { format: 'xlsx', label: t('Download Excel') },
  { format: 'tsv', label: t('Download TSV') },
]

async function run(label: string, slow: boolean, work: () => Promise<void>) {
  const busy = slow ? toast({ title: t('Preparing {label}…', { label }), tone: 'info' }) : undefined
  try {
    await work()
  } catch (e) {
    toast({
      title: t("Couldn't download {label}", { label }),
      description: (e as Error).message,
      tone: 'error',
    })
  } finally {
    if (busy) dismissToast(busy)
  }
}

/** The download items of a Share menu (after Copy link and its separator). */
export function ExportMenuItems({ exp }: { exp: PageExport }) {
  const { query, pdf, name } = exp
  if (!query && !pdf) return null
  return (
    <>
      <MenuSeparator />
      {query &&
        FORMATS.map((f) => (
          <MenuItem
            key={f.format}
            onSelect={() =>
              run(f.format.toUpperCase(), false, () => downloadQuery(query, f.format, name))
            }
          >
            <Download aria-hidden="true" />
            {f.label}
          </MenuItem>
        ))}
      {pdf && (
        <MenuItem
          onSelect={() => run('PDF', true, () => downloadPdf(pdf.siteId, pdf.request(), name))}
        >
          <FileText aria-hidden="true" />
          {t('Download PDF')}
        </MenuItem>
      )}
    </>
  )
}

type DashboardWidget = {
  type: string
  title?: string
  metrics?: string[] | null
  dimension?: string
  limit?: number
  x: number
  y: number
}

/**
 * distribution.md §3: a dashboard's PDF blocks in grid order. Key metrics, charts over time and
 * top lists print; maps, goals, notes and realtime are left out.
 */
export function dashboardBlocks(widgets: DashboardWidget[]): PdfBlock[] {
  const out: PdfBlock[] = []
  for (const w of [...widgets].sort((a, b) => a.y - b.y || a.x - b.x)) {
    const metrics = (w.metrics ?? []).slice(0, 8)
    const title = w.title || undefined
    if (w.type === 'kpi' && metrics.length) out.push({ kind: 'kpis', metrics, title })
    if (w.type === 'timeseries' && metrics[0])
      out.push({ kind: 'chart', metrics: [metrics[0]], title })
    if (w.type === 'breakdown' && metrics.length && w.dimension)
      out.push({ kind: 'top', metrics, dimension: w.dimension, limit: w.limit || 10, title })
  }
  return out
}

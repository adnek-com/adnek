import { Link } from '@tanstack/react-router'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardFooter, CardHeader, CardTitle, ShowAll } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn, TableSearch } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { toRecords, useStats } from '@/lib/api/client'
import { METRICS } from '@/lib/areas'
import {
  formatCount,
  formatDayRange,
  formatMetric,
  formatMoney,
  formatPercent,
  MISSING,
} from '@/lib/format'
import { lower, t, tr } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { parseSort } from '@/lib/search-params'
import { cn } from '@/lib/utils'
import { fileStem } from '../export/export'
import { STEP_FILL } from '../funnels/funnels-api'
import { NoDataEmpty } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import {
  cartToOrder,
  ECOMMERCE_VIEWS,
  type EcommerceView,
  ITEM_METRICS,
  type Order,
  SALES_KPIS,
  useOrders,
} from './ecommerce-api'

type Row = Record<string, unknown>
const link =
  'hit-area inline-flex items-center gap-1 rounded-sm text-body font-medium text-fg hover:underline'

/** KPI strip + trend, then cart to order and the top products. */
export function SalesPage() {
  return (
    <>
      <SiteToolbar title={t('Sales')} />
      <Stack>
        {/* §2.5: a KPI label never wraps; the full name stays in the ⓘ. */}
        <MetricsPanel
          kpis={SALES_KPIS}
          labels={{
            ecommerce_conversion_rate: t('Conversion rate'),
            // UX-12: German labels never wrap or truncate in the six-KPI row.
            abandoned_carts: t('Abandoned carts|short'),
            revenue_per_visit: t('Revenue per visit|short'),
          }}
        />
        <CardGrid layout="6-6">
          <CartToOrder />
          <TopProducts />
        </CardGrid>
      </Stack>
    </>
  )
}

function CartToOrder() {
  const { base, period } = useSite()
  const q = useStats({
    ...base,
    ...period,
    metrics: ['visits', 'cart_visits', 'order_visits', 'abandoned_carts'],
  })
  const r = q.data ? toRecords(q.data)[0] : undefined
  const n = (k: string) => Number(r?.[k] ?? 0)
  const steps = cartToOrder(
    {
      visits: n('visits'),
      cart_visits: n('cart_visits'),
      order_visits: n('order_visits'),
      abandoned_carts: n('abandoned_carts'),
    },
    (f) => formatPercent(f),
    (c) => formatCount(c),
  )
  const empty = r && !n('cart_visits') && !n('order_visits')
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Cart to order')}</CardTitle>
      </CardHeader>
      <CardContent>
        {q.isPending ? (
          <Skeleton className="h-40 w-full" />
        ) : q.isError ? (
          <EmptyState
            error
            title={t("The cart figures couldn't load.")}
            className="px-0"
            onRetry={() => q.refetch()}
            details={q.error.message}
          />
        ) : empty ? (
          <SetupEmpty className="px-0" />
        ) : (
          <ol
            aria-label={t('Cart to order, {from}', {
              from: formatDayRange(period.from, period.to),
            })}
          >
            {steps.map((s) => (
              <li key={s.label} className="flex flex-col gap-1.5 py-2">
                <div className="flex items-baseline justify-between gap-3">
                  <span className="text-body font-medium text-fg">{s.label}</span>
                  <span className="text-body font-medium text-fg tabular-nums">
                    {formatCount(s.count)}
                  </span>
                </div>
                <div aria-hidden="true" className="relative h-6 rounded-e-[4px] bg-muted">
                  <div
                    className={cn('absolute inset-y-0 left-0 rounded-e-[4px]', STEP_FILL)}
                    style={{
                      width: s.count ? `max(2px, ${(s.ofVisits ?? 1) * 100}%)` : '0%',
                    }}
                  />
                </div>
                {s.note && <span className="text-callout text-fg-muted">{s.note}</span>}
              </li>
            ))}
          </ol>
        )}
      </CardContent>
    </Card>
  )
}

/** No carts and no orders in the range: say what to send. */
function SetupEmpty({ className }: { className?: string }) {
  return (
    <EmptyState
      title={t('No sales in this period')}
      className={className}
      link={
        <Link to="/settings/$pane" params={{ pane: 'tracking' }} className={link}>
          {t('Tracking code')}
          <ChevronRight aria-hidden="true" className="size-3.5" />
        </Link>
      }
    >
      {tr('Send {order} on your thank-you page and {cart} when the cart changes.', {
        order: <code className="font-mono">adnek('order', {'{…}'})</code>,
        cart: <code className="font-mono">adnek('cart_update', {'{…}'})</code>,
      })}
    </EmptyState>
  )
}

function TopProducts() {
  const { site, base, period } = useSite()
  const q = useStats({
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    metrics: ['revenue', 'products_sold'],
    dimensions: ['product_name'],
    sort: [{ field: 'revenue', desc: true }],
    limit: 5,
  })
  const rows = q.data ? toRecords(q.data) : []
  // The top 5 by revenue; re-sorting stays within them.
  const [sort, setSort] = useState({ id: 'revenue', desc: true })
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Top products')}</CardTitle>
      </CardHeader>
      <div className="flex flex-1 flex-col pt-3">
        <DataTable
          caption={t('Top 5 products by revenue')}
          rows={rows}
          rowId={(r) => String(r.product_name ?? '')}
          loading={q.isPending}
          loadingRows={5}
          error={q.isError ? q.error.message : undefined}
          onRetry={() => q.refetch()}
          columns={itemColumns('product_name', ['revenue', 'products_sold'], site.currency)}
          sort={sort}
          onSortChange={setSort}
          empty={<EmptyState title={t('No products sold in this period')} />}
        />
      </div>
      {/* §3: "Show all" is a pinned footer, never a header action. */}
      <CardFooter>
        <Link
          to="/sites/$siteId/ecommerce/$view"
          params={{ siteId: String(site.id), view: 'products' }}
          search={((s: Record<string, unknown>) => ({ ...s, sort: undefined })) as never}
          className={link}
        >
          <ShowAll>{t('Show all products')}</ShowAll>
        </Link>
      </CardFooter>
    </Card>
  )
}

const UNNAMED: Record<string, string> = {
  product_name: t('Unnamed product'),
  product_category: t('Uncategorized'),
}

/** A product dimension column (name with the SKU under it) and money-aware metric columns. */
function itemColumns(
  dimension: string,
  metrics: string[],
  currency: string,
): DataTableColumn<Row>[] {
  const label = (r: Row) => String(r[dimension] || UNNAMED[dimension] || MISSING)
  return [
    {
      id: dimension,
      header: dimension === 'product_category' ? t('Category') : t('Product'),
      kind: 'dimension',
      value: label,
      render: (r) =>
        r.product_sku !== undefined ? (
          <>
            <span className={cn(!r[dimension] && 'text-fg-muted')}>{label(r)}</span>
            <span className="font-mono text-callout text-fg-subtle">{String(r.product_sku)}</span>
          </>
        ) : (
          label(r)
        ),
      title: label,
      muted: (r) => !r[dimension],
    },
    ...metrics.map<DataTableColumn<Row>>((m, i) => ({
      id: m,
      // §2.5: a column header never wraps.
      header:
        m === 'products_sold'
          ? t('Sold')
          : m === 'product_views'
            ? t('Views')
            : m === 'revenue'
              ? t('Product revenue')
              : (METRICS[m]?.label ?? m),
      kind: 'metric',
      value: (r) => Number(r[m] ?? 0),
      render: (r) =>
        formatMetric(Number(r[m] ?? 0), METRICS[m]?.unit ?? 'count', 'table', undefined, currency),
      className: i > 0 ? 'max-md:hidden' : undefined,
    })),
  ]
}

const PAGE = 50

/** §4.3: Products or Categories: item KPIs, then one table of every product or category. */
export function ItemsPage({ view }: { view: 'products' | 'categories' }) {
  const { site, base, period, search, setSearch, chips } = useSite()
  const { title, dimension } = ECOMMERCE_VIEWS[view]
  const dims = view === 'products' ? [dimension, 'product_sku'] : [dimension]
  // Revenue first: it sorts, and on phones only the dimension, revenue and share stay (§4.3).
  const metrics = ITEM_METRICS
  const sort = parseSort(search.sort) ?? { id: 'revenue', desc: true }
  const [limit, setLimit] = useState(PAGE)
  const [text, setText] = useState('')
  const [term, setTerm] = useState('')
  useEffect(() => {
    const entry = setTimeout(() => setTerm(text.trim()), 250)
    return () => clearTimeout(entry)
  }, [text])
  // biome-ignore lint/correctness/useExhaustiveDependencies: reset paging whenever the query changes.
  useEffect(() => setLimit(PAGE), [view, term])
  const table = {
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    ...(term ? { filters: [{ dimension, op: 'contains' as const, values: [term] }] } : {}),
    metrics,
    dimensions: dims,
    sort: [{ field: dims.includes(sort.id) ? 'revenue' : sort.id, desc: sort.desc }],
  }
  const q = useStats({
    ...table,
    limit: limit + 1,
    totals: true,
  })
  const totalRow = q.data?.totals
  const all = q.data ? toRecords(q.data) : []
  const rows = all.slice(0, limit)
  const noun = lower(view === 'products' ? t('Products') : t('Categories'))

  // distribution.md §2: the table's own query, every row (item figures carry no visit data: no PDF).
  const exports = {
    name: fileStem('adnek', site.domain, view, period.from, period.to),
    query: table,
  }

  return (
    <>
      <SiteToolbar title={title} exports={exports} />
      <Stack>
        {chips.length > 0 && (
          <Banner tone="info">
            {t(
              "Filters don't apply here: product figures come from the items of orders, carts and product views, which carry no visit data.",
            )}
          </Banner>
        )}
        {/* UX-10: with item metrics the query reads order items, so "revenue" is product revenue
            (price × quantity, no tax, shipping or discounts) and differs from Sales' order revenue.
            The label says so, and the KPI agrees with the table's total. */}
        <MetricsPanel
          kpis={ITEM_METRICS}
          noFilters
          labels={{ revenue: t('Product revenue'), product_views: t('Views') }}
        />
        {/* No card title: it would repeat the h1; search in the header from 10 rows (D18). */}
        <Card>
          <CardHeader>
            <TableSearch
              value={text}
              onChange={setText}
              placeholder={t('Search {noun}…', { noun })}
              rowCount={text || term ? Number.POSITIVE_INFINITY : all.length}
            />
          </CardHeader>
          <CardContent className="px-0 pb-0">
            <DataTable
              caption={t('Ecommerce: {noun} by revenue', { noun })}
              rows={rows}
              rowId={(r) => dims.map((d) => String(r[d] ?? '')).join('\u0000')}
              rowHeight={view === 'products' ? 'double' : undefined}
              loading={q.isPending}
              error={q.isError ? q.error.message : undefined}
              onRetry={() => q.refetch()}
              columns={itemColumns(dimension, metrics, site.currency)}
              share={{
                value: (r) => Number(r.revenue ?? 0),
                total: Math.max(1, Number(totalRow?.revenue ?? 0)),
              }}
              totals={
                totalRow && !term
                  ? Object.fromEntries(
                      metrics.map((m) => [
                        m,
                        formatMetric(
                          Number(totalRow[m] ?? 0),
                          METRICS[m]?.unit ?? 'count',
                          'table',
                          undefined,
                          site.currency,
                        ),
                      ]),
                    )
                  : undefined
              }
              sort={sort}
              onSortChange={(s) =>
                setSearch({
                  sort:
                    s.id === 'revenue' && s.desc ? undefined : `${s.id}.${s.desc ? 'desc' : 'asc'}`,
                })
              }
              stickyClassName="top-(--toolbar-h)"
              empty={
                term ? (
                  <EmptyState title={t('Nothing matches “{term}”', { term })}>
                    {t('Try another search.')}
                  </EmptyState>
                ) : (
                  <NoDataEmpty />
                )
              }
              footnote={t(
                'Product revenue is price × quantity, without tax, shipping or discounts. An order with several products counts in each of them.',
              )}
            />
            {all.length > limit && (
              <div className="flex justify-center border-t p-3">
                <Button onClick={() => setLimit((n) => n + PAGE)}>
                  {t('Load {PAGE} more', { PAGE })}
                </Button>
              </div>
            )}
          </CardContent>
        </Card>
        <p className="sr-only" aria-live="polite">
          {q.isSuccess ? t('{count} {label} shown', { count: rows.length, label: noun }) : ''}
        </p>
      </Stack>
    </>
  )
}

/** §4.4: the newest orders with their items; no visitor data (E4). */
export function OrdersPage() {
  const { site, period, timezone } = useSite()
  const [limit, setLimit] = useState(PAGE)
  // biome-ignore lint/correctness/useExhaustiveDependencies: a new range starts at the first page.
  useEffect(() => setLimit(PAGE), [period.from, period.to])
  const q = useOrders(site.id, period, timezone, limit)
  const [find, setFind] = useState('')
  const all = q.data?.orders ?? []
  // §3: "Find an order…" over the loaded orders (id, product name or SKU).
  const needle = find.trim().toLowerCase()
  const orders = needle
    ? all.filter(
        (o) =>
          o.order_id.toLowerCase().includes(needle) ||
          o.items.some((it) => `${it.name} ${it.sku}`.toLowerCase().includes(needle)),
      )
    : all
  const time = new Intl.DateTimeFormat(currentLocale().locale, {
    timeZone: timezone,
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
  return (
    <>
      <SiteToolbar title={t('Orders')} />
      <Card>
        {/* No card title: it would repeat the h1 (§2.5). */}
        <CardHeader>
          <span className="text-callout text-fg-muted">
            {t('Newest first · {currency}', { currency: site.currency })}
          </span>
          <TableSearch
            value={find}
            onChange={setFind}
            placeholder={t('Find an order…')}
            rowCount={all.length}
          />
        </CardHeader>
        <CardContent className="px-0 pb-0">
          {q.isPending ? (
            <div className="flex flex-col gap-2 p-3">
              {Array.from({ length: 6 }, (_, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: static placeholder rows.
                <Skeleton key={i} className="h-6 w-full" />
              ))}
            </div>
          ) : q.isError ? (
            <EmptyState
              error
              title={t("Orders couldn't load.")}
              onRetry={() => q.refetch()}
              details={q.error.message}
            />
          ) : all.length === 0 ? (
            <SetupEmpty />
          ) : orders.length === 0 ? (
            <EmptyState title={t('No order matches “{find}”', { find: find.trim() })}>
              {t('Try another search.')}
            </EmptyState>
          ) : (
            <div className="w-full max-md:overflow-x-auto">
              <table className="w-full border-collapse text-body">
                <caption className="sr-only">
                  {t('Orders, {range}. No visitor data is shown.', {
                    range: formatDayRange(period.from, period.to),
                  })}
                </caption>
                <thead className="bg-subtle">
                  <tr className="text-headline font-semibold text-fg-muted">
                    <th scope="col" className="h-8 px-3 text-left">
                      {t('Order')}
                    </th>
                    <th scope="col" className="h-8 px-3 text-left max-md:hidden">
                      {t('Time')}
                    </th>
                    <th scope="col" className="h-8 px-3 text-left max-md:hidden">
                      {t('Items')}
                    </th>
                    <th scope="col" className="h-8 w-32 px-3 text-right">
                      {t('Revenue')}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {orders.map((o) => (
                    <OrderRow key={o.order_id} order={o} time={time.format(new Date(o.time))} />
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {all.length >= limit && limit < 500 && (
            <div className="flex justify-center border-t p-3">
              <Button onClick={() => setLimit((n) => Math.min(500, n + PAGE))}>
                {t('Load {PAGE} more', { PAGE })}
              </Button>
            </div>
          )}
        </CardContent>
      </Card>
    </>
  )
}

function OrderRow({ order: o, time }: { order: Order; time: string }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const units = o.items.reduce((n, it) => n + it.quantity, 0)
  const names = o.items.map((it) => it.name || it.sku)
  const money = (v: number) => formatMoney(v, o.currency)
  return (
    <>
      <tr className={cn('border-b hover:bg-muted', open && 'bg-subtle')}>
        <th scope="row" className="px-3 py-2 text-left font-normal">
          <button
            type="button"
            aria-expanded={open}
            aria-controls={id}
            onClick={() => setOpen((v) => !v)}
            className="hit-area inline-flex max-w-full items-center gap-1.5 rounded-sm font-mono text-fg"
          >
            {open ? (
              <ChevronDown aria-hidden="true" className="size-3.5 shrink-0 text-fg-subtle" />
            ) : (
              <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 text-fg-subtle" />
            )}
            <span className="truncate">{o.order_id}</span>
          </button>
          <span className="block pl-5 text-callout text-fg-muted md:hidden">{time}</span>
        </th>
        <td className="px-3 py-2 text-fg-muted tabular-nums max-md:hidden">{time}</td>
        <td className="px-3 py-2 max-md:hidden">
          {o.items.length ? (
            <span className="flex min-w-0 flex-col">
              <span className="tabular-nums">
                {formatCount(units)} {units === 1 ? t('item') : t('items')}
              </span>
              <span className="truncate text-callout text-fg-subtle">
                {names.slice(0, 2).join(', ')}
                {names.length > 2 ? ` +${names.length - 2}` : ''}
              </span>
            </span>
          ) : (
            <span className="text-fg-muted">{t('No items sent')}</span>
          )}
        </td>
        <td className="px-3 py-2 text-right font-medium tabular-nums">
          {money(o.revenue)}
          {o.refunded > 0 && (
            <span className="block text-callout font-normal text-fg-muted">
              {t('{amount} refunded', { amount: money(o.refunded) })}
            </span>
          )}
        </td>
      </tr>
      <tr id={id} hidden={!open} className="border-b bg-subtle">
        <td colSpan={4} className="px-3 pt-1 pb-3">
          {o.items.length > 0 && (
            <table className="mb-2 w-full text-callout">
              <caption className="sr-only">
                {t('Items of order {order_id}', { order_id: o.order_id })}
              </caption>
              <thead className="text-fg-muted">
                <tr>
                  <th scope="col" className="py-1 pr-3 text-left font-medium">
                    {t('Product')}
                  </th>
                  <th scope="col" className="py-1 pr-3 text-left font-medium max-md:hidden">
                    {t('Category')}
                  </th>
                  <th scope="col" className="py-1 pr-3 text-right font-medium">
                    {t('Qty')}
                  </th>
                  <th scope="col" className="py-1 text-right font-medium">
                    {t('Price')}
                  </th>
                </tr>
              </thead>
              <tbody>
                {o.items.map((it) => (
                  <tr key={it.sku}>
                    <th scope="row" className="py-1 pr-3 text-left font-normal">
                      {it.name || it.sku}{' '}
                      <span className="font-mono text-fg-subtle">{it.name ? it.sku : ''}</span>
                    </th>
                    <td className="py-1 pr-3 text-fg-muted max-md:hidden">
                      {it.category || t('Uncategorized')}
                    </td>
                    <td className="py-1 pr-3 text-right tabular-nums">
                      {formatCount(it.quantity)}
                    </td>
                    <td className="py-1 text-right tabular-nums">{money(it.price)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <dl className="grid grid-cols-[auto_auto] justify-end gap-x-6 gap-y-0.5 text-callout tabular-nums">
            {(
              [
                [t('Subtotal'), o.subtotal],
                [t('Tax'), o.tax],
                [t('Shipping'), o.shipping],
                [t('Discount'), o.discount],
              ] as const
            )
              .filter(([, v]) => v)
              .map(([k, v]) => (
                <div key={k} className="contents">
                  <dt className="text-fg-muted">{k}</dt>
                  <dd className="text-right">{k === 'Discount' ? `−${money(v)}` : money(v)}</dd>
                </div>
              ))}
            <dt className="font-medium text-fg">{t('Revenue')}</dt>
            <dd className="text-right font-medium">{money(o.revenue)}</dd>
            {o.refunded > 0 && (
              <>
                <dt className="text-fg-muted">{t('Refunded')}</dt>
                <dd className="text-right">{`−${money(o.refunded)}`}</dd>
              </>
            )}
            {o.original_currency && (
              <>
                <dt className="text-fg-muted">{t('Sent as')}</dt>
                <dd className="text-right">
                  {formatMoney(o.original_revenue, o.original_currency)}
                </dd>
              </>
            )}
          </dl>
        </td>
      </tr>
    </>
  )
}

export function EcommerceViewPage({ view }: { view: EcommerceView }) {
  return view === 'orders' ? <OrdersPage /> : <ItemsPage key={view} view={view} />
}

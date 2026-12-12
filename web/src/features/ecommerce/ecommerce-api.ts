import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type Order = Json<
  paths['/api/v1/sites/{id}/orders']['get']['responses']['200']
>['orders'][number]

/** the Sales KPI strip. */
export const SALES_KPIS = [
  'revenue',
  'orders',
  'average_order_value',
  'ecommerce_conversion_rate',
  'abandoned_carts',
  'revenue_per_visit',
]

/** §4.3: item metrics of the Products and Categories pages; the first sorts. */
export const ITEM_METRICS = ['revenue', 'products_sold', 'orders', 'product_views']

/** The ecommerce views below Sales (URL segment → title, dimension). */
export const ECOMMERCE_VIEWS = {
  products: { title: t('Products'), dimension: 'product_name' },
  categories: { title: t('Categories'), dimension: 'product_category' },
  orders: { title: t('Orders'), dimension: '' },
} as const
export type EcommerceView = keyof typeof ECOMMERCE_VIEWS
export const isEcommerceView = (v: string): v is EcommerceView => Object.hasOwn(ECOMMERCE_VIEWS, v)

/** ⌘K / ledger filter terms of the Ecommerce group. */
export const ECOMMERCE_ALIASES = [
  'ecommerce',
  'e-commerce',
  'shop',
  'sales',
  'revenue',
  'orders',
  'products',
  'categories',
  'cart',
]

export interface Step {
  label: string
  count: number
  /** Share of visits (0–1); undefined for the first step. */
  ofVisits?: number
  /** Text between this step and the previous one. */
  note?: string
}

/**
 * §4.2 "Cart to order": visits → visits with cart → visits with order. Shares are of all visits,
 * so a shop whose orders skip the cart (Matomo orders without a cart update) never shows > 100 %.
 */
export function cartToOrder(
  r: { visits: number; cart_visits: number; order_visits: number; abandoned_carts: number },
  pct: (fraction: number) => string,
  count: (n: number) => string,
): Step[] {
  const share = (n: number) => (r.visits ? n / r.visits : 0)
  return [
    { label: t('Visits'), count: r.visits },
    {
      label: t('With cart'),
      count: r.cart_visits,
      ofVisits: share(r.cart_visits),
      note: t('{pct} of visits added to a cart', { pct: pct(share(r.cart_visits)) }),
    },
    {
      label: t('With order'),
      count: r.order_visits,
      ofVisits: share(r.order_visits),
      note:
        r.abandoned_carts === 1
          ? t('{pct} of visits ordered · {count} cart abandoned', {
              pct: pct(share(r.order_visits)),
              count: count(r.abandoned_carts),
            })
          : t('{pct} of visits ordered · {count} carts abandoned', {
              pct: pct(share(r.order_visits)),
              count: count(r.abandoned_carts),
            }),
    },
  ]
}

/** The orders log of a site in a period, newest first (`listOrders`). */
export function useOrders(siteId: number, period: Period, timezone: string, limit: number) {
  return useQuery({
    queryKey: ['orders', siteId, period, timezone, limit],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/orders', {
          params: { path: { id: siteId }, query: { ...period, timezone, limit } },
        }),
      ),
    placeholderData: keepPreviousData,
  })
}

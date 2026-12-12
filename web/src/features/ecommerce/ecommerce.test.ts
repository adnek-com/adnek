import { describe, expect, it } from 'vitest'
import { formatMetric, formatMoney, MISSING } from '@/lib/format'
import { cartToOrder, isEcommerceView } from './ecommerce-api'

const en = 'en-US'

describe('ecommerce', () => {
  it('formats amounts in the site currency, compact in KPIs', () => {
    expect(formatMoney(1234.5, 'EUR', 'table', en)).toBe('€1,234.50')
    expect(formatMoney(1234.5, 'JPY', 'table', en)).toBe('¥1,235')
    expect(formatMoney(2_480_000, 'USD', 'kpi', en)).toBe('$2.48M')
    expect(formatMoney(12.5, undefined, 'table', en)).toBe('12.50')
    expect(formatMoney(undefined, 'EUR', 'table', en)).toBe(MISSING)
    expect(formatMetric(99.9, 'currency', 'table', en, 'CHF')).toMatch(/CHF\s?99\.90/)
  })

  it('builds cart-to-order steps as shares of visits', () => {
    const steps = cartToOrder(
      { visits: 200, cart_visits: 20, order_visits: 5, abandoned_carts: 16 },
      (f) => `${Math.round(f * 1000) / 10}%`,
      String,
    )
    expect(steps.map((s) => [s.label, s.count, s.ofVisits])).toEqual([
      ['Visits', 200, undefined],
      ['With cart', 20, 0.1],
      ['With order', 5, 0.025],
    ])
    expect(steps[1]?.note).toBe('10% of visits added to a cart')
    expect(steps[2]?.note).toBe('2.5% of visits ordered · 16 carts abandoned')
    const none = cartToOrder(
      { visits: 0, cart_visits: 0, order_visits: 0, abandoned_carts: 1 },
      String,
      String,
    )
    expect(none[2]?.ofVisits).toBe(0)
    expect(none[2]?.note).toMatch(/1 cart abandoned$/)
  })

  it('knows its views', () => {
    expect(isEcommerceView('products')).toBe(true)
    expect(isEcommerceView('orders')).toBe(true)
    expect(isEcommerceView('toString')).toBe(false)
  })
})

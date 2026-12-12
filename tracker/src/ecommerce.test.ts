// @vitest-environment jsdom
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { ecommerce, init, item } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
type adnek = (...args: unknown[]) => void
const adnek: adnek = (...args) => (window as unknown as { adnek: adnek }).adnek(...args)

async function sent() {
  const calls = beacon.mock.calls.slice()
  beacon.mockClear()
  return Promise.all(calls.map(async ([, blob]) => JSON.parse(await (blob as Blob).text())))
}

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.spa = 'false'
  document.head.append(s)
})

describe('ecommerce', () => {
  it('cleans items: strings cut, non-finite numbers dropped', () => {
    expect(item({ sku: 42, name: 'n'.repeat(300), price: Number.NaN, quantity: 2 })).toEqual({
      sku: '42',
      name: 'n'.repeat(200),
      category: undefined,
      price: undefined,
      quantity: 2,
    })
    expect(item(null)).toMatchObject({ sku: undefined })
  })

  it('caps items at 100 and maps total to revenue for carts', () => {
    const items = Array.from({ length: 120 }, (_, i) => ({ sku: `s${i}` }))
    const p = ecommerce('cart_update', { items, total: 9.5 })
    expect(p).toMatchObject({ type: 'cart_update', revenue: 9.5 })
    expect(p.items).toHaveLength(100)
  })

  it('sends product views, cart updates and orders per wire format', async () => {
    init()
    await sent() // the initial pageview
    adnek('product_view', { sku: 'MUG', name: 'Mug', category: 'Kitchen', price: 12.5 })
    adnek('cart_update', { items: [{ sku: 'MUG', price: 12.5, quantity: 2 }], total: 25 })
    adnek('order', {
      id: 'A-1',
      revenue: 33.9,
      tax: 4.9,
      shipping: 4,
      discount: '2',
      currency: 'EUR',
      items: [{ sku: 'MUG', name: 'Mug', price: 12.5, quantity: 2 }],
    })
    const [view, cart, order] = await sent()
    expect(view).toMatchObject({
      site: 7,
      type: 'product_view',
      url: location.href,
      items: [{ sku: 'MUG', name: 'Mug', category: 'Kitchen', price: 12.5 }],
    })
    expect(cart).toMatchObject({
      type: 'cart_update',
      revenue: 25,
      items: [{ sku: 'MUG', price: 12.5, quantity: 2 }],
    })
    expect(order).toMatchObject({
      type: 'order',
      order_id: 'A-1',
      revenue: 33.9,
      tax: 4.9,
      shipping: 4,
      currency: 'EUR',
      items: [{ sku: 'MUG', name: 'Mug', price: 12.5, quantity: 2 }],
    })
    expect(order.discount).toBeUndefined() // a string is not a number
  })

  it('never throws on bad input', async () => {
    expect(() => adnek('order', 'nope')).not.toThrow()
    expect(() => adnek('cart_update', null)).not.toThrow()
    const [order, cart] = await sent()
    expect(order).toMatchObject({ type: 'order', items: [] })
    expect(cart).toMatchObject({ type: 'cart_update', items: [] })
  })
})

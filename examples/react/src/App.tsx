// Typed calls from components. Router navigations are pageviews without code (History API).
import { consent, event, optout, order, setUserId } from '@adnek/tracker'
import { useEffect } from 'react'

export function App({ user }: { user?: { customerId: string } }) {
  // A pseudonymous key, never an e-mail address; sent only with consent.
  useEffect(() => setUserId(user?.customerId ?? null), [user])
  return (
    <main>
      <button
        type="button"
        onClick={() => event('signup_click', { value: 49, props: { plan: 'pro' } })}
      >
        Sign up
      </button>
      <button
        type="button"
        onClick={() =>
          order({
            id: 'A-1001',
            revenue: 49,
            currency: 'EUR',
            items: [{ sku: 'pro', price: 49, quantity: 1 }],
          })
        }
      >
        Buy
      </button>
      <button type="button" onClick={() => consent(false)}>
        Withdraw consent
      </button>
      <button type="button" onClick={optout}>
        Do not count my visits
      </button>
    </main>
  )
}

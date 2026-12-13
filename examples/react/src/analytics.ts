// Tracking setup with the npm package: call startAnalytics() once on the client, before rendering. The options are
// the snippet's attributes (Settings › Tracking & snippets in adnek).
import { consent, init } from '@adnek/tracker'

export function startAnalytics(consented: boolean): void {
  init({
    site: 1,
    api: 'https://m.example.com/e', // the tracking domain's neutral endpoint
    requireConsent: true,
    domains: ['example.com'],
    vitals: true,
  })
  if (consented) consent(true) // on every page load while consent stands
}

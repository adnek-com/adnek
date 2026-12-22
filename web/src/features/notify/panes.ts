import type { ComponentType } from 'react'
import { lazyNamed } from '@/lib/lazy-named'

/** Settings panes of alerts and scheduled reports (notifications.md §2). */
export const NOTIFY_PANES: Record<string, ComponentType> = {
  alerts: lazyNamed(() => import('./alerts-pane'), 'AlertsPane'),
  reports: lazyNamed(() => import('./reports-pane'), 'ReportsPane'),
  channels: lazyNamed(() => import('./channels-pane'), 'ChannelsPane'),
  webhooks: lazyNamed(() => import('./webhooks-pane'), 'WebhooksPane'),
}

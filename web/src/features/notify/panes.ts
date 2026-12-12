import type { ComponentType } from 'react'
import { AlertsPane } from './alerts-pane'
import { ChannelsPane } from './channels-pane'
import { ReportsPane } from './reports-pane'
import { WebhooksPane } from './webhooks-pane'

/** Settings panes of alerts and scheduled reports (notifications.md §2). */
export const NOTIFY_PANES: Record<string, ComponentType> = {
  alerts: AlertsPane,
  reports: ReportsPane,
  channels: ChannelsPane,
  webhooks: WebhooksPane,
}

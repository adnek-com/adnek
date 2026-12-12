import { createFileRoute } from '@tanstack/react-router'
import { SettingsPage } from '@/features/settings/settings'

/** settings.md §2.2 / §3 T1: /settings is the overview at every width; ⌘, opens the last pane. */
export const Route = createFileRoute('/_app/settings/')({
  component: function SettingsIndexRoute() {
    return <SettingsPage pane="overview" />
  },
})

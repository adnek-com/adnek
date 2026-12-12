import { createFileRoute, redirect } from '@tanstack/react-router'
import { PANE_REDIRECTS } from '@/features/settings/panes'
import { SettingsPage } from '@/features/settings/settings'

export interface SettingsSearch {
  /** Collection filter, e.g. Members "invited". */
  status?: string
  /** A ⌘K action the pane performs on arrival ("invite", "new", "add-passkey" …). */
  action?: string
}

const str = (v: unknown) => (typeof v === 'string' && v ? v : undefined)

/** settings.md §2.2: old pane URLs redirect (invitations → members?status=invited, …). */
export const Route = createFileRoute('/_app/settings/$pane')({
  validateSearch: (s: Record<string, unknown>): SettingsSearch => ({
    status: str(s.status),
    action: str(s.action),
  }),
  beforeLoad: ({ params }) => {
    if (params.pane === 'overview') throw redirect({ to: '/settings', replace: true })
    const r = PANE_REDIRECTS[params.pane]
    if (r) {
      throw redirect({
        to: '/settings/$pane',
        params: { pane: r.pane },
        search: r.search ?? {},
        hash: r.hash,
        replace: true,
      })
    }
  },
  component: function SettingsRoute() {
    const { pane } = Route.useParams()
    return <SettingsPage pane={pane} />
  },
})

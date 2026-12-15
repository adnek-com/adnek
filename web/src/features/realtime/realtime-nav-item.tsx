import { Link } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import { formatCount } from '@/lib/format'
import { t } from '@/lib/i18n'
import { STALE_MS, useNow, useRealtime } from '@/lib/realtime'

/** Ledger row "Realtime ● 12 now" (navigation.md §4 Live): visitors in the last 5 minutes. */
export function RealtimeNavItem({
  siteId,
  current,
  page,
}: {
  siteId: number
  current: boolean
  page: boolean
}) {
  const live = useRealtime(siteId)
  const now = useNow(5000)
  const n = live.snapshot?.visitors_now
  const stale = !live.receivedAt || now - live.receivedAt > STALE_MS
  return (
    <NavItem
      label={t('Realtime')}
      current={current}
      page={page}
      value={
        n === undefined ? undefined : t('{count} now', { count: formatCount(n, 'kpi-narrow') })
      }
      // The dot is green and moves only while someone is here; at 0 it is a still, quiet dot.
      live={n === undefined ? undefined : stale || n === 0 ? 'stale' : 'on'}
      loading={n === undefined && live.status !== 'error'}
      description={
        n === undefined
          ? undefined
          : n === 1
            ? t('{n} visitor in the last 5 minutes{value}', {
                n: formatCount(n),
                value: stale ? ', not updating' : '',
              })
            : t('{n} visitors in the last 5 minutes{value}', {
                n: formatCount(n),
                value: stale ? ', not updating' : '',
              })
      }
      render={(p) => (
        <Link to="/sites/$siteId/realtime" params={{ siteId: String(siteId) }} {...p} />
      )}
    />
  )
}

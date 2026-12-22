import { formatDate, formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'

/** "3 min ago" with the absolute time as title; "Never" for null. */
export function RelTime({ iso, never = t('Never') }: { iso?: string | null; never?: string }) {
  if (!iso) return <span className="text-fg-subtle">{never}</span>
  const secs = (Date.now() - new Date(iso).getTime()) / 1000
  const abs = formatDate(iso, { time: true })
  return (
    <time dateTime={iso} title={abs}>
      {secs >= 0 ? formatRelativeTime(secs) : t('until {abs}', { abs })}
    </time>
  )
}

import { Check, EyeOff, RotateCcw } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { formatMetric, MISSING } from '@/lib/format'
import { stateLabel } from './errors-api'

/** An error count, "–" when not measured. Shared by the error groups list and the group detail page. */
export const count = (n: number | undefined) =>
  n === undefined ? MISSING : formatMetric(n, 'count', 'table')

/** A group's state with an icon and a word (never colour alone); open, the norm, is a plain word. */
export function StateLabel({ state }: { state: string }) {
  if (state === 'regressed')
    return (
      <Badge variant="warning" className="inline-flex items-center gap-1">
        <RotateCcw aria-hidden="true" className="size-3" />
        {stateLabel(state)}
      </Badge>
    )
  const Icon = state === 'resolved' ? Check : state === 'ignored' ? EyeOff : undefined
  return (
    <span className="inline-flex items-center gap-1 text-fg-muted">
      {Icon && <Icon aria-hidden="true" className="size-3.5" />}
      {stateLabel(state)}
    </span>
  )
}

/** A release or app version, in one typeface wherever it shows. */
export function Release({ r }: { r: string }) {
  return <span className="font-mono text-callout">{r}</span>
}

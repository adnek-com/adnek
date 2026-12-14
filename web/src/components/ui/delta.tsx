import { ArrowDownRight, ArrowUpRight, Minus } from 'lucide-react'
import { type Delta as DeltaValue, deltaSpoken, deltaText } from '@/lib/compare'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { Tooltip } from './tooltip'

const toneClass = { good: 'text-success', bad: 'text-danger', neutral: 'text-fg-muted' } as const

/**
 * §4.6/§4.7 delta: arrow + signed text, color from good/bad (never up/down alone), no tint.
 * `comparisonLabel` names the period for the tooltip and screen readers ("Oct 12 – Nov 10").
 */
export function Delta({
  delta,
  comparisonLabel,
  previousText,
  focusable = true,
  className,
}: {
  delta: DeltaValue
  comparisonLabel: string
  /** Shown in the tooltip, e.g. "20,711". */
  previousText?: string
  /** False where the container's accessible name already speaks the delta (KPI tiles). */
  focusable?: boolean
  className?: string
}) {
  const text = deltaText(delta)
  const spoken = deltaSpoken(delta, comparisonLabel)
  const tone = delta.kind === 'change' ? delta.tone : 'neutral'
  const Icon =
    delta.kind === 'change' && delta.direction === 'up'
      ? ArrowUpRight
      : delta.kind === 'change' && delta.direction === 'down'
        ? ArrowDownRight
        : delta.kind === 'change'
          ? Minus
          : null
  const tip =
    delta.kind === 'none'
      ? delta.message
      : [
          previousText
            ? t('Previous period ({comparisonLabel}): {previousText}', {
                comparisonLabel,
                previousText,
              })
            : t('Compared to {comparisonLabel}', { comparisonLabel }),
          delta.kind === 'change' ? delta.partialNote : undefined,
        ]
          .filter(Boolean)
          .join('. ')
  return (
    <Tooltip content={tip}>
      <span
        // Focusable so its tooltip (previous value) is reachable by keyboard.
        tabIndex={focusable ? 0 : undefined}
        role="img"
        aria-label={spoken}
        className={cn(
          'hit-area inline-flex items-center gap-0.5 rounded-sm text-callout font-medium tabular-nums whitespace-nowrap',
          delta.kind === 'none' ? 'text-fg-subtle' : toneClass[tone],
          className,
        )}
      >
        {Icon && <Icon aria-hidden="true" className="size-3 shrink-0" strokeWidth={2} />}
        {text}
      </span>
    </Tooltip>
  )
}

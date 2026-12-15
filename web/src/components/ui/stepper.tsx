import { Check } from 'lucide-react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

/**
 * §6 Stepper (setup flow): an ordered list; done steps get a check, the current step
 * aria-current="step". State is shown with an icon and text, never by color alone. Below 640 px
 * only the current step keeps its visible label (the others are numbers, labels for screen
 * readers), so the stepper stays on one line.
 */
export function Stepper({
  steps,
  current,
  className,
}: {
  steps: string[]
  /** Index of the current step; steps before it are done. */
  current: number
  className?: string
}) {
  return (
    <ol className={cn('flex items-center gap-x-3 gap-y-2 sm:flex-wrap', className)}>
      {steps.map((s, i) => {
        const done = i < current
        const now = i === current
        return (
          <li
            key={s}
            aria-current={now ? 'step' : undefined}
            className={cn(
              'flex items-center gap-2 text-callout',
              now ? 'font-medium text-fg' : 'text-fg-muted',
            )}
          >
            <span
              aria-hidden="true"
              className={cn(
                'flex size-6 shrink-0 items-center justify-center rounded-full border text-caption tabular-nums',
                done && 'border-primary bg-primary text-primary-fg',
                now && 'border-fg text-fg',
                !done && !now && 'border-border-input',
              )}
            >
              {done ? <Check className="size-3.5" strokeWidth={2.5} /> : i + 1}
            </span>
            <span className={now ? undefined : 'max-sm:sr-only'}>
              {s}
              {done && <span className="sr-only"> {t('(done)')}</span>}
            </span>
            {i < steps.length - 1 && (
              <span aria-hidden="true" className="h-px w-6 bg-border-strong" />
            )}
          </li>
        )
      })}
    </ol>
  )
}

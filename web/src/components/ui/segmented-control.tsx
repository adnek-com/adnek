import { RadioGroup as R } from 'radix-ui'
import { cn } from '@/lib/utils'

export interface SegmentOption<T extends string> {
  value: T
  label: string
}

/**
 * §6 SegmentedControl: single choice of 2–5 options, radiogroup semantics, arrows move,
 * instant change. Selected thumb has a border and 600 weight so selection does not rely on color.
 */
export function SegmentedControl<T extends string>({
  value,
  onValueChange,
  options,
  label,
  className,
}: {
  value: T
  onValueChange: (v: T) => void
  options: SegmentOption<T>[]
  /** Accessible name of the group. */
  label: string
  className?: string
}) {
  return (
    <R.Root
      aria-label={label}
      value={value}
      onValueChange={(v) => onValueChange(v as T)}
      orientation="horizontal"
      className={cn('inline-flex rounded-lg bg-muted p-0.5', className)}
    >
      {options.map((o) => (
        <R.Item
          key={o.value}
          value={o.value}
          className={cn(
            'min-h-(--control-h-sm) rounded-md border border-transparent px-2.5 text-body font-medium whitespace-nowrap text-fg-muted tabular-nums',
            'hover:text-fg focus-visible:-outline-offset-2',
            'data-[state=checked]:border-border-strong data-[state=checked]:bg-card data-[state=checked]:font-semibold data-[state=checked]:text-fg data-[state=checked]:shadow-xs',
            'dark:data-[state=checked]:bg-(--n-750)',
          )}
        >
          {o.label}
        </R.Item>
      ))}
    </R.Root>
  )
}

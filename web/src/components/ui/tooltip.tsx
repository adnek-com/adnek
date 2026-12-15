import { Tooltip as T } from 'radix-ui'
import type * as React from 'react'
import { cn } from '@/lib/utils'

/** Mount once near the root. 400 ms delay, 300 ms skip delay (§6 Tooltip). */
export function TooltipProvider({ children }: { children: React.ReactNode }) {
  return (
    <T.Provider delayDuration={400} skipDelayDuration={300}>
      {children}
    </T.Provider>
  )
}

/**
 * Inverted tooltip; opens on hover and focus, Esc closes. Never the only way to essential
 * information on touch (use a Popover for metric definitions).
 */
export function Tooltip({
  content,
  children,
  side = 'top',
  delay,
  className,
}: {
  content: React.ReactNode
  children: React.ReactNode
  side?: 'top' | 'right' | 'bottom' | 'left'
  delay?: number
  className?: string
}) {
  if (!content) return children
  return (
    <T.Root delayDuration={delay}>
      <T.Trigger asChild>{children}</T.Trigger>
      <T.Portal>
        <T.Content
          side={side}
          sideOffset={6}
          collisionPadding={8}
          className={cn(
            'z-(--z-tooltip) max-w-70 origin-(--radix-tooltip-content-transform-origin) rounded-lg bg-tooltip px-2 py-1.5 text-callout text-tooltip-fg',
            // The first tooltip fades in; once one is open the next appears instantly (no animation).
            'data-[state=delayed-open]:animate-fade-in data-[state=closed]:animate-fade-out',
            className,
          )}
        >
          {content}
        </T.Content>
      </T.Portal>
    </T.Root>
  )
}

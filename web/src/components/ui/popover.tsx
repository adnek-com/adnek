import { Popover as P } from 'radix-ui'
import type * as React from 'react'
import { cn } from '@/lib/utils'

export const Popover = P.Root
export const PopoverTrigger = P.Trigger
export const PopoverAnchor = P.Anchor
export const PopoverClose = P.Close

/** §6 Popover: floating material, border, shadow; focus moves in, Esc returns it to the trigger. */
export function PopoverContent({
  className,
  align = 'start',
  sideOffset = 6,
  ...props
}: React.ComponentProps<typeof P.Content>) {
  return (
    <P.Portal>
      <P.Content
        align={align}
        sideOffset={sideOffset}
        collisionPadding={8}
        className={cn(
          'material z-(--z-popover) max-h-(--radix-popover-content-available-height) overflow-auto rounded-lg border p-3 text-fg shadow-floating outline-none',
          'data-[state=open]:animate-pop-in',
          className,
        )}
        {...props}
      />
    </P.Portal>
  )
}

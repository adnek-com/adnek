import { Check, ChevronRight } from 'lucide-react'
import { DropdownMenu as M } from 'radix-ui'
import type * as React from 'react'
import { cn } from '@/lib/utils'

export const Menu = M.Root
export const MenuTrigger = M.Trigger
export const MenuGroup = M.Group
export const MenuRadioGroup = M.RadioGroup
export const MenuSub = M.Sub

const content =
  'material z-(--z-popover) min-w-44 max-h-(--radix-dropdown-menu-content-available-height) overflow-auto rounded-lg border p-1 text-body text-fg shadow-floating outline-none origin-(--radix-dropdown-menu-content-transform-origin) data-[state=open]:animate-pop-in data-[state=closed]:animate-pop-out'
// Concentric radius: 8 px container − 4 px padding = 4 px items (§3.6).
const item =
  'relative flex min-h-(--row-h) cursor-default select-none items-center gap-2 rounded-sm px-2 outline-none data-[highlighted]:bg-selected data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-fg-muted'

export function MenuContent({
  className,
  sideOffset = 6,
  align = 'start',
  ...props
}: React.ComponentProps<typeof M.Content>) {
  return (
    <M.Portal>
      <M.Content
        sideOffset={sideOffset}
        align={align}
        collisionPadding={8}
        className={cn(content, className)}
        {...props}
      />
    </M.Portal>
  )
}

export function MenuItem({
  className,
  destructive,
  shortcut,
  children,
  ...props
}: React.ComponentProps<typeof M.Item> & { destructive?: boolean; shortcut?: string }) {
  return (
    <M.Item
      className={cn(item, destructive && 'text-danger [&_svg]:text-danger', className)}
      {...props}
    >
      {children}
      {shortcut && (
        <kbd className="ml-auto pl-4 font-mono text-caption text-fg-subtle">{shortcut}</kbd>
      )}
    </M.Item>
  )
}

/** Single-choice item (menuitemradio) with a trailing check (§6 Compare/Segment menu). */
export function MenuRadioItem({
  className,
  children,
  ...props
}: React.ComponentProps<typeof M.RadioItem>) {
  return (
    <M.RadioItem className={cn(item, 'pr-8', className)} {...props}>
      {children}
      <M.ItemIndicator className="absolute right-2 inline-flex">
        <Check aria-hidden="true" className="text-fg!" />
      </M.ItemIndicator>
    </M.RadioItem>
  )
}

export function MenuLabel({ className, ...props }: React.ComponentProps<typeof M.Label>) {
  return (
    <M.Label className={cn('px-2 pt-2 pb-1 text-headline text-fg-subtle', className)} {...props} />
  )
}

export function MenuSeparator({ className, ...props }: React.ComponentProps<typeof M.Separator>) {
  return <M.Separator className={cn('-mx-1 my-1 h-px bg-border', className)} {...props} />
}

export function MenuSubTrigger({
  className,
  children,
  ...props
}: React.ComponentProps<typeof M.SubTrigger>) {
  return (
    <M.SubTrigger className={cn(item, 'data-[state=open]:bg-selected', className)} {...props}>
      {children}
      <ChevronRight aria-hidden="true" className="ml-auto" />
    </M.SubTrigger>
  )
}

export function MenuSubContent({ className, ...props }: React.ComponentProps<typeof M.SubContent>) {
  return (
    <M.Portal>
      <M.SubContent sideOffset={4} className={cn(content, className)} {...props} />
    </M.Portal>
  )
}

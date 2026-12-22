import { Check, ChevronsUpDown } from 'lucide-react'
import { Select as S } from 'radix-ui'
import type * as React from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { buttonVariants } from './button'

export interface SelectOption {
  value: string
  label: string
  disabled?: boolean
  /** The label's type style, in the list and the trigger (e.g. font-mono for release numbers). */
  className?: string
}

/** §6 Select for ≤ 15 fixed options (use Combobox for searchable lists). */
export function Select({
  value,
  onValueChange,
  options,
  placeholder = t('Select…'),
  className,
  disabled,
  ...aria
}: {
  value?: string
  onValueChange: (v: string) => void
  options: SelectOption[]
  placeholder?: string
  className?: string
  disabled?: boolean
  id?: string
  'aria-label'?: string
  'aria-invalid'?: boolean
  'aria-describedby'?: string
}) {
  return (
    <S.Root value={value} onValueChange={onValueChange} disabled={disabled}>
      <S.Trigger
        {...aria}
        className={cn(
          buttonVariants({ variant: 'secondary' }),
          'w-full justify-between font-normal aria-invalid:border-danger data-[placeholder]:text-fg-subtle',
          className,
        )}
      >
        <S.Value placeholder={placeholder} />
        <S.Icon asChild>
          <ChevronsUpDown aria-hidden="true" className="text-fg-subtle" />
        </S.Icon>
      </S.Trigger>
      <S.Portal>
        <S.Content
          position="popper"
          sideOffset={6}
          collisionPadding={8}
          className="material z-(--z-popover) max-h-80 min-w-(--radix-select-trigger-width) overflow-hidden rounded-lg border text-body text-fg shadow-floating origin-(--radix-select-content-transform-origin) data-[state=open]:animate-pop-in data-[state=closed]:animate-pop-out"
        >
          <S.Viewport className="p-1">
            {options.map((o) => (
              <S.Item
                key={o.value}
                value={o.value}
                disabled={o.disabled}
                className="relative flex min-h-(--row-h) cursor-default select-none items-center rounded-sm pr-8 pl-2 outline-none data-[highlighted]:bg-selected data-[disabled]:opacity-50"
              >
                <S.ItemText>
                  {o.className ? <span className={o.className}>{o.label}</span> : o.label}
                </S.ItemText>
                <S.ItemIndicator className="absolute right-2 inline-flex">
                  <Check aria-hidden="true" className="size-4" />
                </S.ItemIndicator>
              </S.Item>
            ))}
          </S.Viewport>
        </S.Content>
      </S.Portal>
    </S.Root>
  )
}

export type SelectProps = React.ComponentProps<typeof Select>

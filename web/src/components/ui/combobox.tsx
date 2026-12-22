import { Command } from 'cmdk'
import { Check, ChevronsUpDown } from 'lucide-react'
import { useState } from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { buttonVariants } from './button'
import { Popover, PopoverContent, PopoverTrigger } from './popover'

export interface ComboboxOption {
  value: string
  label: string
  /** Secondary text, e.g. the catalog description or a visitor count. */
  hint?: string
  group?: string
}

/**
 * §6 Combobox: searchable list (cmdk handles listbox semantics, aria-activedescendant and fuzzy
 * ranking). Highlighted item = --selected; chosen item gets a trailing check.
 */
export function Combobox({
  value,
  onValueChange,
  options,
  placeholder = t('Select…'),
  searchPlaceholder = t('Search…'),
  emptyText = t('No results'),
  label,
  className,
  ...aria
}: {
  value?: string
  onValueChange: (v: string) => void
  options: ComboboxOption[]
  placeholder?: string
  searchPlaceholder?: string
  emptyText?: string
  /** Accessible name of the trigger. */
  label: string
  className?: string
  /** Set by Field: links the trigger to its <label>, helper and error. */
  id?: string
  'aria-invalid'?: boolean
  'aria-describedby'?: string
}) {
  const [open, setOpen] = useState(false)
  const selected = options.find((o) => o.value === value)
  const groups = [...new Set(options.map((o) => o.group ?? ''))]
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        {...aria}
        role="combobox"
        aria-expanded={open}
        aria-label={label}
        className={cn(
          buttonVariants({ variant: 'secondary' }),
          'w-full justify-between font-normal aria-invalid:border-danger',
          !selected && 'text-fg-subtle',
          className,
        )}
      >
        <span className="truncate">{selected?.label ?? placeholder}</span>
        <ChevronsUpDown aria-hidden="true" className="text-fg-subtle" />
      </PopoverTrigger>
      <PopoverContent className="w-(--radix-popover-trigger-width) min-w-64 p-1">
        <ComboboxList
          options={options}
          groups={groups}
          value={value}
          searchPlaceholder={searchPlaceholder}
          emptyText={emptyText}
          onSelect={(v) => {
            onValueChange(v)
            setOpen(false)
          }}
        />
      </PopoverContent>
    </Popover>
  )
}

export function ComboboxList({
  options,
  groups,
  value,
  searchPlaceholder,
  emptyText,
  onSelect,
}: {
  options: ComboboxOption[]
  groups: string[]
  value?: string
  searchPlaceholder: string
  emptyText: string
  onSelect: (v: string) => void
}) {
  return (
    <Command
      label={searchPlaceholder}
      className="flex flex-col"
      filter={(v, search, keywords) =>
        `${v} ${keywords?.join(' ') ?? ''}`.toLowerCase().includes(search.toLowerCase()) ? 1 : 0
      }
    >
      <Command.Input
        placeholder={searchPlaceholder}
        className="mb-1 min-h-(--control-h) border-b bg-transparent px-2 text-body outline-none placeholder:text-fg-subtle"
      />
      <Command.List className="max-h-72 overflow-auto">
        <Command.Empty className="px-2 py-6 text-center text-callout text-fg-muted">
          {emptyText}
        </Command.Empty>
        {groups.map((g) => (
          <Command.Group
            key={g}
            heading={g || undefined}
            className="[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:text-headline [&_[cmdk-group-heading]]:text-fg-subtle"
          >
            {options
              .filter((o) => (o.group ?? '') === g)
              .map((o) => (
                <Command.Item
                  key={o.value}
                  value={o.value}
                  keywords={[o.label, o.hint ?? '']}
                  onSelect={() => onSelect(o.value)}
                  className="relative flex min-h-(--row-h) cursor-default items-center gap-2 rounded-sm py-1 pr-8 pl-2 text-body data-[selected=true]:bg-selected"
                >
                  <span className="flex min-w-0 flex-col">
                    <span className="truncate">{o.label}</span>
                    {o.hint && (
                      <span className="truncate text-callout text-fg-muted">{o.hint}</span>
                    )}
                  </span>
                  {o.value === value && (
                    <Check aria-hidden="true" className="absolute right-2 size-4" />
                  )}
                </Command.Item>
              ))}
          </Command.Group>
        ))}
      </Command.List>
    </Command>
  )
}

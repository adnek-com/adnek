import { Command } from 'cmdk'
import { CornerDownLeft, type LucideIcon, MessagesSquare, Search } from 'lucide-react'
import { Dialog as D } from 'radix-ui'
import type * as React from 'react'
import { useEffect, useMemo, useState } from 'react'
import { t, tr } from '@/lib/i18n'

export interface PaletteItem {
  id: string
  label: string
  group: 'Go to' | 'Data' | 'Actions' | 'Recent'
  icon?: LucideIcon
  shortcut?: string
  /** Extra search terms, e.g. Matomo aliases ("Acquisition" for Sources). */
  keywords?: string[]
  /** Listed only once the user types (e.g. sites beyond the recent five). */
  searchOnly?: boolean
  /** A short trailing note, e.g. "Off — turn on in Features" for a switched-off module. */
  hint?: string
  onSelect: () => void
}

/**
 * Ranking (v3 §3 ⌘K): a title prefix first, then a word in the title, then an alias, then a fuzzy
 * match of the title. `keywords[0]` is the title (PaletteRow puts it there).
 */
export function paletteScore(search: string, keywords: string[] = []): number {
  const q = search.trim().toLowerCase()
  if (!q) return 1
  const [title = '', ...aliases] = keywords.map((k) => k.toLowerCase())
  if (title.startsWith(q)) return 1
  if (title.split(/[\s›:/]+/).some((w) => w.startsWith(q))) return 0.9
  if (aliases.some((a) => a.startsWith(q))) return 0.7
  if (title.includes(q) || aliases.some((a) => a.includes(q))) return 0.5
  let i = 0
  for (const ch of title) if (ch === q[i]) i++
  return i === q.length ? 0.2 : 0
}

/**
 * cmdk's filter for one query (m7): fuzzy hits (< 0.5) are dropped once any item matches by prefix,
 * word, or alias, so "goal" lists Goals and New goal without "Organization › General" noise.
 */
export function paletteFilter(
  items: Pick<PaletteItem, 'label' | 'keywords'>[],
  search: string,
): (keywords?: string[]) => number {
  const strong = items.some((i) => paletteScore(search, [i.label, ...(i.keywords ?? [])]) >= 0.5)
  return (keywords) => {
    const n = paletteScore(search, keywords)
    return strong && n < 0.5 ? 0 : n
  }
}

const GROUPS: PaletteItem['group'][] = ['Recent', 'Go to', 'Data', 'Actions']

/**
 * §5.7 / §6 CommandPalette: one place to find anything. Sections Go to · Data · Actions, plus
 * "Ask adnek" as the last row when `onAsk` is set and the text reads like a question.
 */
export function CommandPalette({
  open,
  onOpenChange,
  items,
  onAsk,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  items: PaletteItem[]
  onAsk?: (question: string) => void
}) {
  const [search, setSearch] = useState('')
  useEffect(() => {
    if (!open) setSearch('')
  }, [open])
  const filter = useMemo(() => paletteFilter(items, search), [items, search])
  const looksLikeQuestion = search.trim().split(/\s+/).length >= 3 || search.trim().endsWith('?')
  const run = (fn: () => void) => {
    onOpenChange(false)
    fn()
  }
  return (
    <D.Root open={open} onOpenChange={onOpenChange}>
      <D.Portal>
        <D.Overlay
          data-scrim
          className="fixed inset-0 z-(--z-overlay) bg-overlay data-[state=open]:animate-fade-in"
        />
        <D.Content
          aria-describedby={undefined}
          className="material fixed top-[15vh] left-1/2 z-(--z-overlay) w-[calc(100vw-2rem)] max-w-[640px] -translate-x-1/2 overflow-hidden rounded-xl border text-fg shadow-dialog outline-none data-[state=open]:animate-pop-in"
        >
          <D.Title className="sr-only">{t('Command palette')}</D.Title>
          <Command
            label={t('Command palette')}
            loop
            filter={(_value, _s, keywords) => filter(keywords)}
          >
            <div className="flex items-center gap-2 border-b px-4">
              <Search aria-hidden="true" className="size-4 shrink-0 text-fg-subtle" />
              <Command.Input
                value={search}
                onValueChange={setSearch}
                placeholder={t('Search reports, websites, apps, actions…')}
                className="min-h-12 w-full bg-transparent text-prose outline-none placeholder:text-fg-subtle"
              />
            </div>
            <Command.List className="max-h-[min(420px,60vh)] overflow-auto p-1.5">
              <Command.Empty className="px-3 py-8 text-center text-callout text-fg-muted">
                {t('No results for "{search}"', { search })}
                {/* m7: data values aren't searchable here yet (P1); say where to find them. */}
                <span className="mt-1 block">
                  {t('To find data such as a country or a page, open a report and use Filter (F).')}
                </span>
              </Command.Empty>
              {GROUPS.map((g) => {
                const groupItems = items.filter(
                  (i) => i.group === g && (!i.searchOnly || search.trim() !== ''),
                )
                if (groupItems.length === 0) return null
                return (
                  <Command.Group
                    key={g}
                    heading={t(g)}
                    className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:text-headline [&_[cmdk-group-heading]]:text-fg-subtle"
                  >
                    {groupItems.map((i) => (
                      <PaletteRow key={i.id} item={i} onRun={run} />
                    ))}
                  </Command.Group>
                )
              })}
              {onAsk && looksLikeQuestion && (
                <Command.Group
                  forceMount
                  heading={t('Ask adnek')}
                  className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:text-headline [&_[cmdk-group-heading]]:text-fg-subtle"
                >
                  <Command.Item
                    forceMount
                    value={`ask ${search}`}
                    onSelect={() => run(() => onAsk(search))}
                    className="flex min-h-10 cursor-default items-center gap-3 rounded-md px-2.5 text-body data-[selected=true]:bg-selected"
                  >
                    <MessagesSquare aria-hidden="true" className="size-4 shrink-0 text-fg-muted" />
                    <span className="truncate">{t('Ask adnek: "{search}"', { search })}</span>
                  </Command.Item>
                </Command.Group>
              )}
            </Command.List>
            <div className="flex items-center gap-4 border-t px-4 py-2 text-caption text-fg-subtle">
              <span>
                {tr('{kbd} {kbd2} to navigate', { kbd: <Kbd>↑</Kbd>, kbd2: <Kbd>↓</Kbd> })}
              </span>
              <span className="inline-flex items-center gap-1">
                {tr('{kbd} to open', {
                  kbd: (
                    <Kbd>
                      <CornerDownLeft aria-hidden="true" className="size-3" />
                    </Kbd>
                  ),
                })}
              </span>
              <span>{tr('{kbd} to close', { kbd: <Kbd>esc</Kbd> })}</span>
            </div>
          </Command>
        </D.Content>
      </D.Portal>
    </D.Root>
  )
}

function PaletteRow({ item, onRun }: { item: PaletteItem; onRun: (fn: () => void) => void }) {
  const Icon = item.icon
  return (
    <Command.Item
      value={item.id}
      keywords={[item.label, ...(item.keywords ?? [])]}
      onSelect={() => onRun(item.onSelect)}
      className="flex min-h-10 cursor-default items-center gap-3 rounded-md px-2.5 text-body data-[selected=true]:bg-selected"
    >
      {Icon && <Icon aria-hidden="true" className="size-4 shrink-0 text-fg-muted" />}
      <span className="min-w-0 flex-1 truncate">{item.label}</span>
      {item.hint && <span className="shrink-0 text-callout text-fg-subtle">{item.hint}</span>}
      {item.shortcut && <Kbd>{item.shortcut}</Kbd>}
    </Command.Item>
  )
}

export function Kbd({ children }: { children: React.ReactNode }) {
  return (
    <kbd className="inline-flex min-w-5 items-center justify-center rounded-xs bg-subtle px-1.5 py-0.5 font-mono text-caption text-fg-subtle">
      {children}
    </kbd>
  )
}

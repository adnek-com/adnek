import { useBlocker } from '@tanstack/react-router'
import type * as React from 'react'
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react'
import { createPortal } from 'react-dom'
import { useShell } from '@/components/layout/shell-context'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

/* settings.md §6: every edit-in-place form group registers here. While any is dirty the SaveBar sits
   in the bar's leading slot (the one save location, v3 §2.10), Ctrl/⌘ S saves, and leaving the
   pane asks to discard. */

export interface DirtyGroupOptions {
  dirty: boolean
  /** Saves the group; may return a promise. Toast "Changes saved" and error display are the pane's. */
  onSave: () => unknown
  /** Resets the fields to the stored values. */
  onDiscard: () => void
  saving?: boolean
  /** Field errors: Save focuses the first `aria-invalid` field instead of saving. */
  invalid?: boolean
}

export interface DirtyGroup {
  id: string
  name: string
  dirty: boolean
  saving: boolean
  invalid: boolean
  save: () => void
  discard: () => void
  /** Set by `GroupSaveActions`: locates the group's section (heading, invalid fields). */
  anchor: React.RefObject<HTMLDivElement | null>
}

const groups = new Map<string, DirtyGroup>()
const listeners = new Set<() => void>()
let snapshot: DirtyGroup[] = []
function emit() {
  snapshot = [...groups.values()]
  for (const l of listeners) l()
}
const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}
const useGroups = () =>
  useSyncExternalStore(
    subscribe,
    () => snapshot,
    () => snapshot,
  )

const section = (g: DirtyGroup) => g.anchor.current?.closest('section') ?? null

function focusFirstInvalid(g: DirtyGroup) {
  const scope: ParentNode = section(g) ?? document
  scope.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus()
}

/** Moves focus to the group's heading when the focused element is about to disappear. */
function rescueFocus(from: HTMLElement | null, g: DirtyGroup | undefined) {
  if (!from?.contains(document.activeElement) || !g) return
  const h = section(g)?.querySelector<HTMLElement>('h2, h3')
  if (!h) return
  if (!h.hasAttribute('tabindex')) h.tabIndex = -1
  h.focus({ preventScroll: true })
}

/**
 * Registers one edit-in-place form group ('Details') with the pane's SaveBar. Render
 * `<GroupSaveActions group={…} />` after the group's last field.
 */
export function useDirtyGroup(name: string, opts: DirtyGroupOptions): DirtyGroup {
  const id = useId()
  const latest = useRef(opts)
  latest.current = opts
  const anchor = useRef<HTMLDivElement>(null)
  const dirty = opts.dirty
  const saving = opts.saving ?? false
  const invalid = opts.invalid ?? false
  const save = useCallback(() => {
    const o = latest.current
    if (!o.dirty || o.saving) return
    const g = groups.get(id)
    if (o.invalid) {
      if (g) focusFirstInvalid(g)
      return
    }
    void o.onSave()
  }, [id])
  const discard = useCallback(() => latest.current.onDiscard(), [])
  useEffect(() => {
    groups.set(id, { id, name, dirty, saving, invalid, save, discard, anchor })
    emit()
  }, [id, name, dirty, saving, invalid, save, discard])
  useEffect(
    () => () => {
      groups.delete(id)
      emit()
    },
    [id],
  )
  return { id, name, dirty, saving, invalid, save, discard, anchor }
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/** 'Details' or "2 sections". */
const dirtyLabel = (dirty: DirtyGroup[]) =>
  dirty.length === 1 ? (dirty[0]?.name ?? '') : t('{count} sections', { count: dirty.length })

/**
 * Marks the end of a group (locates its section for focus rescue and invalid fields). Save and
 * Discard live only in the bar (ui-refinement-v3 §2.10: one save location, no layout shift).
 */
export function GroupSaveActions({ group }: { group: DirtyGroup; className?: string }) {
  return <div ref={group.anchor} hidden />
}

/**
 * Mount once per settings page. Shows the SaveBar in the bar's leading slot (a fixed bar above the
 * tab bar on phones) while any group is dirty, announces the first dirty once per group, saves on
 * Ctrl/⌘ S, and guards leaving the pane.
 */
export function SaveBar() {
  const shell = useShell()
  const all = useGroups()
  const dirty = all.filter((g) => g.dirty)
  const dirtyRef = useRef(dirty)
  dirtyRef.current = dirty
  const [message, setMessage] = useState('')
  const announced = useRef(new Set<string>())

  useEffect(() => {
    const ids = new Set(dirty.map((g) => g.id))
    for (const id of announced.current) if (!ids.has(id)) announced.current.delete(id)
    const fresh = dirty.find((g) => !announced.current.has(g.id))
    if (fresh) {
      for (const g of dirty) announced.current.add(g.id)
      setMessage(
        isMac
          ? t('Unsaved changes in {name}. Save with Command S.', { name: fresh.name })
          : t('Unsaved changes in {name}. Save with Control S.', { name: fresh.name }),
      )
    } else if (dirty.length === 0) setMessage('')
  })

  const saveAll = useCallback(() => {
    for (const g of dirtyRef.current) g.save()
  }, [])
  const discardAll = useCallback(() => {
    for (const g of dirtyRef.current) g.discard()
  }, [])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey || e.key.toLowerCase() !== 's') return
      // Dialogs and sheets save themselves (§5.2).
      if (e.defaultPrevented || document.querySelector('[role="dialog"], [role="alertdialog"]'))
        return
      e.preventDefault()
      saveAll()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [saveAll])

  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) =>
      dirtyRef.current.length > 0 && current.pathname !== next.pathname,
    enableBeforeUnload: () => dirtyRef.current.length > 0,
    withResolver: true,
  })

  const bar = dirty.length > 0 && (
    <BarContent
      label={dirtyLabel(dirty)}
      saving={dirty.some((g) => g.saving)}
      onSave={saveAll}
      onDiscard={discardAll}
      rescue={dirty[0]}
      phone={!shell?.scopeSlot}
    />
  )
  return (
    <>
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      {bar && (shell?.scopeSlot ? createPortal(bar, shell.scopeSlot) : bar)}
      {blocker.status === 'blocked' && (
        <Dialog open onOpenChange={(o) => !o && blocker.reset()}>
          <DialogContent role="alertdialog" hideClose>
            <DialogHeader>
              <DialogTitle>
                {t('Discard unsaved changes in {dirtyLabel}?', { dirtyLabel: dirtyLabel(dirty) })}
              </DialogTitle>
              <DialogDescription>{t('Your edits haven’t been saved.')}</DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button autoFocus onClick={() => blocker.reset()}>
                {t('Keep editing')}
              </Button>
              <Button variant="danger" onClick={() => blocker.proceed()}>
                {t('Discard')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </>
  )
}

function BarContent({
  label,
  saving,
  onSave,
  onDiscard,
  rescue,
  phone,
}: {
  label: string
  saving: boolean
  onSave: () => void
  onDiscard: () => void
  rescue?: DirtyGroup
  phone: boolean
}) {
  const ref = useRef<HTMLDivElement>(null)
  const rescueRef = useRef(rescue)
  rescueRef.current = rescue
  useLayoutEffect(() => {
    const el = ref.current
    return () => rescueFocus(el, rescueRef.current)
  }, [])
  return (
    <div
      ref={ref}
      data-savebar
      className={cn(
        'flex min-w-0 items-center gap-3',
        phone &&
          'material fixed inset-x-0 bottom-[calc(3.0625rem+env(safe-area-inset-bottom))] z-(--z-bars) border-t px-4 py-2',
      )}
    >
      <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-fg" />
      <p className="min-w-0 flex-1 truncate text-body">
        <span className="font-semibold text-fg">{t('Unsaved changes')}</span>
        <span className="text-fg-muted"> {t('in {label}', { label })}</span>
      </p>
      <Button variant="ghost" size="sm" onClick={onDiscard} disabled={saving}>
        {t('Discard')}
      </Button>
      <Button
        variant="primary"
        size="sm"
        onClick={onSave}
        loading={saving}
        aria-keyshortcuts="Control+S Meta+S"
      >
        {t('Save changes')}
        {!phone && (
          <kbd className="font-sans text-caption text-primary-fg/70 pointer-coarse:hidden">
            {isMac ? '⌘S' : t('Ctrl S')}
          </kbd>
        )}
      </Button>
    </div>
  )
}

import type * as React from 'react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { DialogFooter, Sheet, SheetContent } from '@/components/ui/dialog'
import { t } from '@/lib/i18n'

/* The create/edit sheet next to a list (settings.md §5.2): one item open at a time, ⌘/Ctrl S
   saves, leaving a dirty editor asks inline, focus returns to the invoker. */

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/** Which item the sheet edits, and the question before a dirty editor is left. */
export function useEditorSheet<T extends number | 'new'>() {
  const [open, setOpen] = useState<T | null>(null)
  /** A switch or close requested while the editor is dirty: the footer asks first. */
  const [pending, setPending] = useState<T | null>()
  const dirtyRef = useRef(false)
  const submitRef = useRef<() => void>(() => {})
  const restore = useRef<HTMLElement | null>(null)
  const newButton = useRef<HTMLButtonElement>(null)

  function go(item: T | null) {
    setPending(undefined)
    dirtyRef.current = false
    setOpen(item)
  }
  function request(item: T | null) {
    if (item === open) return
    if (item !== null && document.activeElement instanceof HTMLElement)
      restore.current = document.activeElement
    if (dirtyRef.current) setPending(item)
    else go(item)
  }
  useEffect(() => {
    if (open !== null) return
    const el = restore.current
    restore.current = null
    if (el) (el.isConnected ? el : newButton.current)?.focus()
  }, [open])

  return {
    open,
    go,
    request,
    /** The footer shows "Discard changes?". */
    confirm: pending !== undefined,
    keep: () => setPending(undefined),
    discard: () => go(pending ?? null),
    dirtyRef,
    submitRef,
    newButton,
    /** Where focus goes once the sheet closes (default: the invoker); null: leave it alone. */
    focusOnClose: (el: HTMLElement | null) => {
      restore.current = el
    },
  }
}

/** Publishes the editor's state to its sheet (after render, never during it). */
export function useEditorRefs(
  dirtyRef: React.RefObject<boolean>,
  submitRef: React.RefObject<() => void>,
  dirty: boolean,
  submit: () => void,
) {
  useLayoutEffect(() => {
    dirtyRef.current = dirty
    submitRef.current = submit
  })
}

/** `SheetContent` where ⌘/Ctrl S runs the editor's submit. */
export function EditorSheetContent({
  submitRef,
  ...props
}: React.ComponentProps<typeof SheetContent> & { submitRef: React.RefObject<() => void> }) {
  return (
    <SheetContent
      onKeyDown={(e) => {
        if (e.key.toLowerCase() === 's' && (e.metaKey || e.ctrlKey) && !e.altKey) {
          e.preventDefault()
          submitRef.current()
        }
      }}
      {...props}
    />
  )
}

/**
 * The editor's footer: "⌘S saves", Cancel and Save; inline "Discard changes?" while closing dirty
 * and an inline question while deleting. Without `onSave` (read-only) only the close button stays.
 */
export function EditorFooter({
  confirm,
  onKeep,
  onDiscard,
  onCancel,
  cancelLabel = t('Cancel'),
  deleting,
  saveLabel,
  saveDisabled,
  saving,
  onSave,
}: {
  confirm: boolean
  onKeep: () => void
  onDiscard: () => void
  onCancel: () => void
  cancelLabel?: string
  deleting?: {
    question: string
    confirm: string
    pending: boolean
    onKeep: () => void
    onDelete: () => void
  }
  saveLabel: string
  saveDisabled?: boolean
  saving?: boolean
  onSave?: () => void
}) {
  const ask = (question: string, buttons: React.ReactNode) => (
    <>
      <p role="status" className="text-callout text-fg">
        {question}
      </p>
      <span className="flex gap-3">{buttons}</span>
    </>
  )
  return (
    <DialogFooter className="justify-between">
      {deleting ? (
        ask(
          deleting.question,
          <>
            <Button autoFocus onClick={deleting.onKeep}>
              {t('Cancel')}
            </Button>
            <Button variant="danger" loading={deleting.pending} onClick={deleting.onDelete}>
              {deleting.confirm}
            </Button>
          </>,
        )
      ) : confirm ? (
        ask(
          t('Discard changes?'),
          <>
            <Button autoFocus onClick={onKeep}>
              {t('Keep editing')}
            </Button>
            <Button variant="danger" onClick={onDiscard}>
              {t('Discard')}
            </Button>
          </>,
        )
      ) : (
        <>
          {onSave && (
            <p className="text-caption text-fg-subtle pointer-coarse:hidden">
              {t('{keys} saves', { keys: isMac ? '⌘S' : t('Ctrl S') })}
            </p>
          )}
          <span className="ml-auto flex gap-3">
            <Button onClick={onCancel}>{cancelLabel}</Button>
            {onSave && (
              <Button
                variant="primary"
                disabled={saveDisabled}
                loading={saving}
                aria-keyshortcuts="Control+S Meta+S"
                onClick={onSave}
              >
                {saveLabel}
              </Button>
            )}
          </span>
        </>
      )}
    </DialogFooter>
  )
}

/** What an editor inside `EditorSheet` gets: the dirty and submit refs and the inline discard question. */
export type EditorShell = {
  dirtyRef: React.RefObject<boolean>
  submitRef: React.RefObject<() => void>
  confirm: boolean
  onKeep: () => void
  onCancel: () => void
  onDiscard: () => void
}

/**
 * A stand-alone editor sheet (no list next to it): ⌘/Ctrl S submits, a dirty close asks inline
 * (the footer's "Discard changes?").
 */
export function EditorSheet({
  onClose,
  onCloseAutoFocus,
  children,
}: {
  onClose: () => void
  onCloseAutoFocus?: React.ComponentProps<typeof SheetContent>['onCloseAutoFocus']
  children: (shell: EditorShell) => React.ReactNode
}) {
  const dirty = useRef(false)
  const submit = useRef<() => void>(() => {})
  const [confirm, setConfirm] = useState(false)
  const close = () => (dirty.current ? setConfirm(true) : onClose())
  return (
    <Sheet open onOpenChange={(o) => !o && close()}>
      <EditorSheetContent submitRef={submit} onCloseAutoFocus={onCloseAutoFocus}>
        {children({
          dirtyRef: dirty,
          submitRef: submit,
          confirm,
          onKeep: () => setConfirm(false),
          onCancel: close,
          onDiscard: onClose,
        })}
      </EditorSheetContent>
    </Sheet>
  )
}

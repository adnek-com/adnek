import { type ComponentProps, type ReactNode, type RefObject, useRef, useState } from 'react'
import { Sheet, SheetContent } from './dialog'

/** A sheet whose ⌘/Ctrl S submits the editor behind `submitRef`. */
export function SaveSheet({
  onClose,
  submitRef,
  onCloseAutoFocus,
  children,
}: {
  onClose: () => void
  submitRef: RefObject<() => void>
  onCloseAutoFocus?: ComponentProps<typeof SheetContent>['onCloseAutoFocus']
  children: ReactNode
}) {
  return (
    <Sheet open onOpenChange={(o) => !o && onClose()}>
      <SheetContent
        onCloseAutoFocus={onCloseAutoFocus}
        onKeyDown={(e) => {
          if (e.key.toLowerCase() === 's' && (e.metaKey || e.ctrlKey) && !e.altKey) {
            e.preventDefault()
            submitRef.current()
          }
        }}
      >
        {children}
      </SheetContent>
    </Sheet>
  )
}

/** What an editor inside EditorSheet gets: the dirty and submit refs and the inline discard question. */
export type EditorShell = {
  dirtyRef: RefObject<boolean>
  submitRef: RefObject<() => void>
  confirm: boolean
  onKeep: () => void
  onCancel: () => void
  onDiscard: () => void
}

/** SaveSheet where a dirty close asks inline (the footer's "Discard changes?"). */
export function EditorSheet({
  onClose,
  onCloseAutoFocus,
  children,
}: {
  onClose: () => void
  onCloseAutoFocus?: ComponentProps<typeof SheetContent>['onCloseAutoFocus']
  children: (shell: EditorShell) => ReactNode
}) {
  const dirty = useRef(false)
  const submit = useRef<() => void>(() => {})
  const [confirm, setConfirm] = useState(false)
  const close = () => (dirty.current ? setConfirm(true) : onClose())
  return (
    <SaveSheet onClose={close} submitRef={submit} onCloseAutoFocus={onCloseAutoFocus}>
      {children({
        dirtyRef: dirty,
        submitRef: submit,
        confirm,
        onKeep: () => setConfirm(false),
        onCancel: close,
        onDiscard: onClose,
      })}
    </SaveSheet>
  )
}

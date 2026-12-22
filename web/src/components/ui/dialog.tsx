import { X } from 'lucide-react'
import { Dialog as D } from 'radix-ui'
import * as React from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { IconButton } from './button'

export const Dialog = D.Root
export const DialogTrigger = D.Trigger
export const DialogClose = D.Close

function Overlay() {
  return (
    <D.Overlay
      data-scrim
      className="fixed inset-0 z-(--z-overlay) bg-overlay data-[state=open]:animate-fade-in data-[state=closed]:animate-fade-out"
    />
  )
}

/** settings.md §5.1: alert 440, md 560 (default), lg 720 (list editors, TOTP). */
const dialogWidth = {
  alert: 'max-w-110',
  md: 'max-w-140',
  lg: 'max-w-180',
} as const
export type DialogSize = keyof typeof dialogWidth

/**
 * The scrolling body shared by dialogs and sheets: header and footer stick to its edges (they carry
 * their own vertical padding, so the body drops its own when they are present).
 */
const body =
  'flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto overscroll-contain px-6 pt-6 pb-6 has-[[data-slot=dialog-header]]:pt-0 has-[[data-slot=dialog-footer]]:pb-0'

/** Below 48rem: full screen; the sticky header is the top bar (title + ✕), the footer stays docked. */
const fullScreenPhone =
  'max-md:top-0 max-md:left-0 max-md:h-dvh max-md:max-h-dvh max-md:w-full max-md:max-w-none max-md:translate-x-0 max-md:translate-y-0 max-md:rounded-none max-md:border-0'

function CloseButton() {
  return (
    <D.Close asChild>
      <IconButton
        label={t('Close')}
        tooltip={false}
        size="icon-sm"
        className="absolute top-4 right-4 z-20"
      >
        <X aria-hidden="true" />
      </IconButton>
    </D.Close>
  )
}

/**
 * §6 / settings.md §5.1 Dialog: opaque raised surface on a scrim; focus trap, Esc, focus return
 * (Radix). Max 85 dvh: the body scrolls, header and footer stay. `role="alertdialog"` defaults to the
 * 440 px alert (centred, stacked full-width buttons on phones). `lg` and `fullScreen` dialogs (step
 * flows) go full screen below 48rem.
 */
export function DialogContent({
  className,
  size,
  fullScreen,
  children,
  hideClose = false,
  ...props
}: React.ComponentProps<typeof D.Content> & {
  size?: DialogSize
  /** Full screen below 48rem (step dialogs). Default: only `lg`. */
  fullScreen?: boolean
  hideClose?: boolean
}) {
  const s: DialogSize = size ?? (props.role === 'alertdialog' ? 'alert' : 'md')
  // Radix returns focus only to a <DialogTrigger>. Dialogs opened from state return it to the
  // control that had focus when they opened (settings.md §5.2). Captured on open, not on mount:
  // many dialogs stay mounted while closed.
  const opener = React.useRef<Element | null>(null)
  return (
    <D.Portal>
      <Overlay />
      <D.Content
        data-size={s}
        className={cn(
          'group/dialog fixed top-1/2 left-1/2 z-(--z-overlay) flex max-h-[85dvh] w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 flex-col overflow-hidden rounded-xl border bg-raised text-fg shadow-dialog outline-none',
          'data-[state=open]:animate-pop-in data-[state=closed]:animate-pop-out',
          dialogWidth[s],
          (fullScreen ?? s === 'lg') && fullScreenPhone,
        )}
        {...props}
        onOpenAutoFocus={(e) => {
          opener.current = document.activeElement
          props.onOpenAutoFocus?.(e)
        }}
        onCloseAutoFocus={(e) => {
          props.onCloseAutoFocus?.(e)
          const el = opener.current
          opener.current = null
          if (e.defaultPrevented || !(el instanceof HTMLElement) || !el.isConnected) return
          if (el === document.body) return
          e.preventDefault()
          el.focus()
        }}
      >
        <div data-slot="dialog-body" className={cn(body, className)}>
          {children}
        </div>
        {!hideClose && <CloseButton />}
      </D.Content>
    </D.Portal>
  )
}

const sheetSide = {
  // v3 §2.10: item sheets start below the bar and never cover it.
  right:
    'top-(--toolbar-h) right-0 bottom-0 h-[calc(100dvh-var(--toolbar-h))] w-[min(var(--sheet-w),100vw)] border-t border-l max-md:w-full data-[state=open]:animate-sheet-in-right data-[state=closed]:animate-sheet-out-right',
  left: 'inset-y-0 left-0 h-full w-[min(17.5rem,100vw)] border-r data-[state=open]:animate-sheet-in-left data-[state=closed]:animate-sheet-out-left',
  bottom:
    'inset-x-0 bottom-0 max-h-[85dvh] rounded-t-xl border-t pb-[env(safe-area-inset-bottom)] data-[state=open]:animate-sheet-in-bottom data-[state=closed]:animate-sheet-out-bottom',
} as const

/**
 * settings.md §5.3 (v3 §2.10): inside a `CollectionPage`, `true` when the content is ≥ 64rem wide
 * (the item sheet docks as a grid column), `false` below (a modal sheet on a scrim). `null`
 * elsewhere.
 */
export const SheetDockContext = React.createContext<boolean | null>(null)

/** Content width ≥ `rem` (container rule for JS: which sheet variant to use). */
function useMinWidth(ref: React.RefObject<HTMLElement | null>, rem: number): boolean {
  const [ok, setOk] = React.useState(false)
  // Layout effect + a synchronous first measure: a sheet opened right away (⌘K "New goal") never
  // renders as a modal first (accept-uidesign F3).
  React.useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const px = () =>
      rem * (Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16)
    setOk(el.getBoundingClientRect().width >= px())
    if (typeof ResizeObserver !== 'function') return
    const ro = new ResizeObserver(([e]) => setOk((e?.contentRect.width ?? 0) >= px()))
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref, rem])
  return ok
}

/**
 * v3 §2.10 (§5.13.10): the content next to an item sheet. From a content width of 64rem the sheet
 * docks as a second grid column (the list stays visible and usable); below that it is a modal
 * sheet on a scrim. Used by CollectionPage and by report pages that create in place (Goals,
 * Funnels).
 */
export function SheetDock({
  sheet,
  children,
}: {
  sheet?: React.ReactNode
  children: React.ReactNode
}) {
  const ref = React.useRef<HTMLDivElement>(null)
  const docked = useMinWidth(ref, 64)
  return (
    <SheetDockContext.Provider value={docked}>
      <div
        ref={ref}
        className="grid items-start gap-(--set-gap) has-[>[data-sheet-slot]>*]:grid-cols-[minmax(0,1fr)_var(--sheet-w)]"
      >
        <div className="flex min-w-0 flex-col">{children}</div>
        {docked ? (
          <div data-sheet-slot className="min-w-0 empty:hidden">
            {sheet}
          </div>
        ) : (
          sheet
        )}
      </div>
    </SheetDockContext.Provider>
  )
}

/** Dialog root for item sheets: non-modal while docked (a region, no focus trap). */
export function Sheet(props: React.ComponentProps<typeof D.Root>) {
  const docked = React.useContext(SheetDockContext) === true
  return <D.Root modal={!docked} {...props} />
}

export type SheetVariant = 'modal' | 'overlay' | 'docked'

/**
 * §6 Sheet: side or bottom panel. Variants (settings.md §5.3, v3 §2.10):
 * - `modal`: on a scrim (mobile nav, Ask below 1280 px);
 * - `overlay`: an item sheet that cannot dock: since v3 the same as `modal` (an overlay without a
 *   scrim is not allowed); kept as a name for callers;
 * - `docked`: rendered in place (the CollectionPage sheet column), a labelled region, Esc closes,
 *   focus is not trapped. Use with `<Sheet>` so the root is non-modal.
 * Default: from `SheetDockContext` inside a CollectionPage, else `modal`.
 */
export function SheetContent({
  className,
  side = 'right',
  variant,
  children,
  ...props
}: React.ComponentProps<typeof D.Content> & {
  side?: keyof typeof sheetSide
  variant?: SheetVariant
}) {
  const dock = React.useContext(SheetDockContext)
  const v: SheetVariant = variant ?? (dock === null ? 'modal' : dock ? 'docked' : 'overlay')
  const inner = (
    <div data-slot="dialog-body" className={cn(body, className)}>
      {side === 'bottom' && v !== 'docked' && (
        <div
          aria-hidden="true"
          className="mx-auto -mt-3 h-1 w-9 shrink-0 rounded-full bg-border-strong"
        />
      )}
      {children}
    </div>
  )
  if (v === 'docked') {
    return (
      <D.Content
        role="region"
        // The list next to it stays usable: clicks and focus outside never close the sheet.
        onInteractOutside={(e) => e.preventDefault()}
        className="sticky top-[calc(var(--toolbar-h)+1rem)] flex max-h-[calc(100dvh-var(--toolbar-h)-2rem)] w-full flex-col overflow-hidden rounded-lg border bg-raised text-fg outline-none"
        {...props}
      >
        {inner}
        <CloseButton />
      </D.Content>
    )
  }
  return (
    <D.Portal>
      <Overlay />
      <D.Content
        className={cn(
          'fixed z-(--z-overlay) flex flex-col overflow-hidden bg-raised text-fg shadow-dialog outline-none',
          sheetSide[side],
        )}
        {...props}
      >
        {inner}
        <CloseButton />
      </D.Content>
    </D.Portal>
  )
}

/** Sticky inside a dialog/sheet body (the top bar on full-screen phones). */
export function DialogHeader({
  className,
  step,
  stepCount,
  stepName,
  children,
  ...props
}: React.ComponentProps<'div'> & {
  /** Step flows: "Step n of m" above the title. */
  step?: number
  stepCount?: number
  /** Names the step: "Step 1 of 2 · Who and what role" (m17). */
  stepName?: string
}) {
  return (
    <div
      data-slot="dialog-header"
      className={cn(
        'flex flex-col gap-1 pr-8',
        'in-data-[slot=dialog-body]:sticky in-data-[slot=dialog-body]:top-0 in-data-[slot=dialog-body]:z-10 in-data-[slot=dialog-body]:-mx-6 in-data-[slot=dialog-body]:bg-raised in-data-[slot=dialog-body]:px-6 in-data-[slot=dialog-body]:pt-6 in-data-[slot=dialog-body]:pr-14 in-data-[slot=dialog-body]:pb-2',
        className,
      )}
      {...props}
    >
      {step !== undefined && stepCount !== undefined && (
        <p className="text-caption text-fg-subtle">
          {t('Step {step} of {stepCount}', { step, stepCount })}
          {stepName && ` · ${stepName}`}
        </p>
      )}
      {children}
    </div>
  )
}

/**
 * `true` around a step that is hidden but kept mounted (ReauthGate): its title and description
 * render as plain elements, so only the visible step names and describes the dialog.
 */
export const DialogStepHidden = React.createContext(false)

export function DialogTitle({ className, ...props }: React.ComponentProps<typeof D.Title>) {
  const hidden = React.useContext(DialogStepHidden)
  const cls = cn('text-title2 text-fg', className)
  if (hidden) return <h2 className={cls}>{props.children}</h2>
  return <D.Title className={cls} {...props} />
}

export function DialogDescription({
  className,
  ...props
}: React.ComponentProps<typeof D.Description>) {
  const hidden = React.useContext(DialogStepHidden)
  const cls = cn('text-callout text-fg-muted', className)
  if (hidden) return <p className={cls}>{props.children}</p>
  return <D.Description className={cls} {...props} />
}

/**
 * Actions trailing: secondary first, then primary/danger. Sticky at the body's bottom edge (12 × 24
 * × 20). Alerts on phones stack full-width buttons, primary on top.
 */
export function DialogFooter({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        'mt-2 flex flex-wrap items-center justify-end gap-3',
        'in-data-[slot=dialog-body]:sticky in-data-[slot=dialog-body]:bottom-0 in-data-[slot=dialog-body]:z-10 in-data-[slot=dialog-body]:-mx-6 in-data-[slot=dialog-body]:mt-auto in-data-[slot=dialog-body]:bg-raised in-data-[slot=dialog-body]:px-6 in-data-[slot=dialog-body]:pt-3 in-data-[slot=dialog-body]:pb-5',
        'max-md:group-data-[size=alert]/dialog:flex-col-reverse max-md:group-data-[size=alert]/dialog:items-stretch',
        className,
      )}
      {...props}
    />
  )
}

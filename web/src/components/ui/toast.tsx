import { AlertTriangle, CheckCircle2, Info, X } from 'lucide-react'
import { Toast as T } from 'radix-ui'
import { useSyncExternalStore } from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

export interface ToastInput {
  title: string
  description?: string
  tone?: 'success' | 'info' | 'error'
  action?: { label: string; onClick: () => void }
  /** Auto-dismiss after this many ms (default 6 s; errors stay). */
  duration?: number
}
interface ToastItem extends ToastInput {
  id: number
}

let items: ToastItem[] = []
let nextId = 1
const listeners = new Set<() => void>()
const emit = () => {
  for (const l of listeners) l()
}

/** Shows a toast for the result of a user action (never for data errors; those stay in the card). */
export function toast(item: ToastInput): number {
  const id = nextId++
  items = [...items, { ...item, id }].slice(-3) // max 3 stacked
  emit()
  return id
}

export function dismissToast(id: number): void {
  items = items.filter((item) => item.id !== id)
  emit()
}

const icons = { success: CheckCircle2, info: Info, error: AlertTriangle }
const iconColor = { success: 'text-success', info: 'text-info', error: 'text-danger' }

/** Mount once. Success/info auto-dismiss after 6 s (paused on hover/focus); errors stay. */
export function Toaster() {
  const list = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => {
        listeners.delete(l)
      }
    },
    () => items,
    () => items,
  )
  return (
    <T.Provider swipeDirection="right" duration={6000} label={t('Notification')}>
      {list.map((item) => {
        const tone = item.tone ?? 'success'
        const Icon = icons[tone]
        return (
          <T.Root
            key={item.id}
            type={tone === 'error' ? 'foreground' : 'background'}
            duration={tone === 'error' ? Number.POSITIVE_INFINITY : (item.duration ?? 6000)}
            onOpenChange={(open) => !open && dismissToast(item.id)}
            className="material flex w-full items-start gap-3 rounded-lg border p-3 text-fg shadow-floating data-[state=open]:animate-pop-in"
          >
            <Icon aria-hidden="true" className={cn('mt-0.5 size-4 shrink-0', iconColor[tone])} />
            <div className="flex min-w-0 flex-1 flex-col gap-0.5">
              <T.Title className="text-body font-medium">{item.title}</T.Title>
              {item.description && (
                <T.Description className="text-callout text-fg-muted">
                  {item.description}
                </T.Description>
              )}
            </div>
            {item.action && (
              <T.Action altText={item.action.label} asChild>
                <button
                  type="button"
                  onClick={item.action.onClick}
                  className="min-h-(--control-h-sm) rounded-md px-2 text-body font-medium text-fg hover:bg-muted"
                >
                  {item.action.label}
                </button>
              </T.Action>
            )}
            <T.Close
              aria-label={t('Dismiss')}
              className="hit-area inline-flex size-6 items-center justify-center rounded-md text-fg-muted hover:bg-muted hover:text-fg"
            >
              <X aria-hidden="true" className="size-3.5" />
            </T.Close>
          </T.Root>
        )
      })}
      <T.Viewport className="fixed right-0 bottom-0 z-60 m-0 flex w-full max-w-[392px] list-none flex-col gap-2 p-4 outline-none max-md:right-1/2 max-md:translate-x-1/2 max-md:pb-[calc(1rem+3.0625rem+env(safe-area-inset-bottom))]" />
    </T.Provider>
  )
}

import { useEffect, useRef } from 'react'
import { t } from '@/lib/i18n'

/** The one shortcut map (design-system §7 / hig-audit §5.2 #12), shown by the "?" sheet. */
export const SHORTCUTS: { keys: string; label: string }[] = [
  { keys: t('⌘K / Ctrl K'), label: t('Command palette') },
  { keys: t('⌘, / Ctrl ,'), label: t('Settings') },
  { keys: '⌘\\ / Ctrl \\', label: t('Show or hide the sidebar') },
  { keys: '?', label: t('Keyboard shortcuts') },
  { keys: '/', label: t('Search the current table (⌘K where there is none)') },
  { keys: 'f', label: t('Add filter') },
  { keys: 'd', label: t('Open the date range') },
  { keys: '[  ]', label: t('Previous / next period') },
  { keys: 't', label: t('Today') },
  { keys: 'c', label: t('Cycle comparison (previous → last year → off)') },
  {
    keys: t('g then o · r · p · s · l · v · e · a'),
    label: t(
      'Go to Overview · Realtime · Pages · Sources · Locations · Devices · Events · All websites and apps',
    ),
  },
  { keys: '↑ ↓ / j k', label: t('Move between table rows') },
  { keys: t('Enter · Shift Enter'), label: t('Filter by the row · open its detail') },
  { keys: t('⌘[ / Alt ←'), label: t('Back (undoes the last filter or range change)') },
  { keys: t('Esc'), label: t('Close the popover, palette or dialog') },
]

const SINGLE_KEYS = 'adnek_single_keys'

/** WCAG 2.1.4: single-key shortcuts can be turned off. */
export function singleKeysEnabled(): boolean {
  try {
    return localStorage.getItem(SINGLE_KEYS) !== 'off'
  } catch {
    return true
  }
}

export function setSingleKeysEnabled(on: boolean): void {
  try {
    if (on) localStorage.removeItem(SINGLE_KEYS)
    else localStorage.setItem(SINGLE_KEYS, 'off')
  } catch {
    // Storage blocked: the choice lasts for this page only.
  }
}

// Text entry (any editable host, IME composition) and modal or popup layers own their keys.
const OWNED =
  'input,textarea,select,[contenteditable]:not([contenteditable="false"]),[role="textbox"],' +
  '[role="combobox"],[role="dialog"],[role="alertdialog"],[role="menu"],[role="listbox"]'

function typing(e: KeyboardEvent): boolean {
  const item = e.target as HTMLElement | null
  return e.isComposing || Boolean(item?.closest?.(OWNED))
}

/**
 * Single-key shortcuts (no modifiers, never while typing or inside a dialog/menu). `handlers` maps
 * a key ("f", "[", "g o") to an action; "g x" sequences wait 1.5 s for the second key.
 */
export function useSingleKeys(handlers: Record<string, () => void>): void {
  const ref = useRef(handlers)
  ref.current = handlers
  useEffect(() => {
    let prefix = ''
    let timer: ReturnType<typeof setTimeout> | undefined
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented || typing(e)) return
      if (!singleKeysEnabled()) return
      const key = prefix ? `${prefix} ${e.key}` : e.key
      prefix = ''
      clearTimeout(timer)
      const fn = ref.current[key]
      if (fn) {
        e.preventDefault()
        fn()
      } else if (Object.keys(ref.current).some((k) => k.startsWith(`${e.key} `))) {
        prefix = e.key
        timer = setTimeout(() => {
          prefix = ''
        }, 1500)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onKey)
      clearTimeout(timer)
    }
  }, [])
}

/** Clicks the control marked data-shortcut="<name>" (or the first button inside it). */
export function clickShortcutTarget(name: string): void {
  const el = document.querySelector<HTMLElement>(`[data-shortcut="${name}"]`)
  const target = el?.matches('button') ? el : el?.querySelector<HTMLElement>('button')
  target?.click()
}

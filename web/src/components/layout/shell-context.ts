import { createContext, useContext } from 'react'
import type { Site } from '@/lib/api/client'

/** Shell state the route-level page head and scope controls need (navigation.md §13). */
export interface Shell {
  openPalette: () => void
  openShortcuts: () => void
  ledgerHidden: boolean
  toggleLedger: () => void
  /** The bar's scope slot (≥ 768); pages portal their scope controls into it. */
  scopeSlot: HTMLElement | null
  /**
   * Bar width in px, snapped to 0, 544 or 704 (container rule: compare folds < 34rem, Search
   * icon-only < 44rem).
   */
  barWidth: number
  sites: Site[]
  site?: Site
}
export const ShellCtx = createContext<Shell | null>(null)
export const useShell = () => useContext(ShellCtx)

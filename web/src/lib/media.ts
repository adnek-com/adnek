import { useCallback, useLayoutEffect, useState, useSyncExternalStore } from 'react'

/** Live media query match (prefers-contrast, prefers-reduced-motion, pointer …). */
export function useMediaQuery(query: string): boolean {
  // Stable per query: an inline function would make React resubscribe on every render.
  const subscribe = useCallback(
    (onChange: () => void) => {
      if (typeof matchMedia !== 'function') return () => {}
      const m = matchMedia(query)
      m.addEventListener('change', onChange)
      return () => m.removeEventListener('change', onChange)
    },
    [query],
  )
  return useSyncExternalStore(
    subscribe,
    () => typeof matchMedia === 'function' && matchMedia(query).matches,
    () => false,
  )
}

export const useReducedMotion = () => useMediaQuery('(prefers-reduced-motion: reduce)')
export const useMoreContrast = () => useMediaQuery('(prefers-contrast: more)')

/**
 * Whether an element is at least `rem` wide: the container rule for layouts CSS container queries
 * cannot switch (a table that becomes a list, a sheet that docks). Pass the returned ref to the
 * element; a layout effect measures it before the first paint.
 */
export function useMinWidth<E extends HTMLElement = HTMLElement>(
  rem: number,
): [(el: E | null) => void, boolean] {
  const [el, setEl] = useState<E | null>(null)
  const [ok, setOk] = useState(false)
  useLayoutEffect(() => {
    if (!el) return
    const px = () =>
      rem * (Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16)
    setOk(el.getBoundingClientRect().width >= px())
    if (typeof ResizeObserver !== 'function') return
    const ro = new ResizeObserver(([e]) => setOk((e?.contentRect.width ?? 0) >= px()))
    ro.observe(el)
    return () => ro.disconnect()
  }, [el, rem])
  return [setEl, ok]
}

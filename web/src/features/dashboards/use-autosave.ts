import { type RefObject, useCallback, useEffect, useRef } from 'react'

/**
 * Saves `value` 600 ms after its last change while `dirty` is set, and at once when the page goes
 * away inside that window.
 */
export function useAutosave<T>(value: T, dirty: RefObject<boolean>, save: (v: T) => void) {
  const latest = useRef({ value, save })
  latest.current = { value, save }
  const flush = useCallback(() => {
    if (!dirty.current) return
    dirty.current = false
    latest.current.save(latest.current.value)
  }, [dirty])
  // biome-ignore lint/correctness/useExhaustiveDependencies: every new value restarts the delay
  useEffect(() => {
    const timer = setTimeout(flush, 600)
    return () => clearTimeout(timer)
  }, [value, flush])
  useEffect(() => flush, [flush])
}

import { useNavigate, useSearch } from '@tanstack/react-router'
import { useEffect, useRef } from 'react'

/**
 * Starts a ⌘K action (`?action=…`) once the pane is ready, then drops only `action` from the URL.
 */
export function usePaneAction(ready: boolean, run: (action: string) => void) {
  const { action } = useSearch({ strict: false }) as { action?: string }
  const navigate = useNavigate()
  const runRef = useRef(run)
  runRef.current = run
  useEffect(() => {
    if (!ready || !action) return
    runRef.current(action)
    void navigate({
      to: '.',
      search: ((s: Record<string, unknown>) => ({ ...s, action: undefined })) as never,
      replace: true,
    })
  }, [ready, action, navigate])
}

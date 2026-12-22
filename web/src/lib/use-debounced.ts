import { useEffect, useState } from 'react'

/** `value` once it has stopped changing for `ms` (search as you type without a request per key). */
export function useDebounced<T>(value: T, ms = 300): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const item = setTimeout(() => setV(value), ms)
    return () => clearTimeout(item)
  }, [value, ms])
  return v
}

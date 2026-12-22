import { type ComponentType, lazy } from 'react'

/** `React.lazy` for a named export: its module becomes its own chunk, loaded on first render. */
export const lazyNamed = <K extends string>(
  load: () => Promise<Record<K, ComponentType>>,
  name: K,
) => lazy(() => load().then((m) => ({ default: m[name] })))

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook } from '@testing-library/react'
import { expect, it } from 'vitest'
import { metricInfo, useMetricInfo } from './metrics'

// Charts memoise on these objects: a new one per call redrew every widget on each pointer move.
it('useMetricInfo answers with one object per id', () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } })
  const { result, rerender } = renderHook(() => useMetricInfo(), {
    wrapper: ({ children }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>,
  })
  const first = result.current('visitors')
  rerender()
  expect(result.current('visitors')).toBe(first)
})

it('takes the good direction from the catalog entry, also for goal metrics', () => {
  const crashes = { id: 'crashes', name: 'Crashes', unit: 'count', good_direction: 'down' } as const
  expect(metricInfo('crashes', [crashes])).toMatchObject({ label: 'Crashes', good: 'down' })
  expect(metricInfo('goal:1:revenue', [])).toMatchObject({ unit: 'count', good: 'up' })
})

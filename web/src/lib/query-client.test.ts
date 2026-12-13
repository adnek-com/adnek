import { describe, expect, it } from 'vitest'
import { ApiError } from '@/lib/api/client'
import { queryClient } from './query-client'

const { retry, retryDelay } = queryClient.getDefaultOptions().queries as {
  retry: (n: number, e: unknown) => boolean
  retryDelay: (n: number, e: unknown) => number
}

describe('query retries', () => {
  it('retries the query limit (429) after Retry-After, but not other client errors', () => {
    const busy = new ApiError(429, 'busy', 'rate_limited', 2)
    expect(retry(0, busy)).toBe(true)
    expect(retry(3, busy)).toBe(true)
    expect(retry(4, busy)).toBe(false)
    expect(retryDelay(0, busy)).toBeGreaterThanOrEqual(2000)
    expect(retryDelay(0, busy)).toBeLessThan(3000)
    expect(retry(0, new ApiError(400, 'bad'))).toBe(false)
    expect(retry(0, new ApiError(500, 'down'))).toBe(true)
    expect(retry(2, new ApiError(500, 'down'))).toBe(false)
  })
})

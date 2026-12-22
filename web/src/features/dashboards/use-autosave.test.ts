import { renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useAutosave } from './use-autosave'

afterEach(() => vi.useRealTimers())

describe('useAutosave', () => {
  it('debounces, and flushes a pending change on unmount', () => {
    vi.useFakeTimers()
    const save = vi.fn()
    const dirty = { current: false }
    const view = renderHook((v: string) => useAutosave(v, dirty, save), { initialProps: 'a' })
    dirty.current = true
    view.rerender('b')
    vi.advanceTimersByTime(600)
    expect(save.mock.calls).toEqual([['b']])
    dirty.current = true
    view.rerender('c')
    view.unmount()
    expect(save.mock.calls).toEqual([['b'], ['c']])
  })
})

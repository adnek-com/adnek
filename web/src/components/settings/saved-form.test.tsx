import { act, renderHook } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { useSavedForm } from './saved-form'

const toForm = (s: { issuer: string; domains: string[] }) => ({ ...s, secret: '' })

describe('useSavedForm', () => {
  it('keeps edits when the stored data changes, and load() clears write-only fields', () => {
    const { result, rerender } = renderHook((saved) => useSavedForm(saved, toForm), {
      initialProps: { issuer: 'a', domains: [] as string[] },
    })
    act(() => result.current.set({ issuer: 'edited', secret: 's3cr3t' }))
    rerender({ issuer: 'a', domains: ['acme.example'] })
    expect(result.current.form).toEqual({
      issuer: 'edited',
      secret: 's3cr3t',
      domains: ['acme.example'],
    })
    act(() => result.current.load({ issuer: 'edited', domains: ['acme.example'] }))
    expect(result.current.form.secret).toBe('')
  })
})

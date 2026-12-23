import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/lib/api/client'
import { withPoW } from './api'
import { sha256, solve } from './pow'

const required = (challenge: string, bits: number) =>
  new ApiError(428, 'solve it', 'pow_required', undefined, { challenge, bits })

describe('proof of work', () => {
  it('finds the same answer as the server (internal/iam SolvePoW)', async () => {
    expect(await solve('1.1800000000.12.nonce.mac', 12)).toBe('1.1800000000.12.nonce.mac:8258')
  })

  it('solves without crypto.subtle (plain-http instances are no insecure-context lockout)', async () => {
    const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
    expect(hex(sha256(new TextEncoder().encode('abc')))).toBe(
      'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad',
    )
    const long = new TextEncoder().encode('a'.repeat(119)) // padding spills into a third block
    expect(hex(sha256(long))).toBe(hex(new Uint8Array(await crypto.subtle.digest('SHA-256', long))))
    vi.stubGlobal('crypto', { getRandomValues: crypto.getRandomValues.bind(crypto) })
    try {
      expect(globalThis.crypto.subtle).toBeUndefined()
      expect(await solve('1.1800000000.12.nonce.mac', 12)).toBe('1.1800000000.12.nonce.mac:8258')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('a pow_required answer is solved and the call retried with it', async () => {
    const sent: (string | undefined)[] = []
    let working = false
    const out = await withPoW(
      async (pow) => {
        sent.push(pow)
        if (!pow) throw required('1.1800000000.12.nonce.mac', 12)
        return 'signed in'
      },
      () => {
        working = true
      },
    )
    expect(out).toBe('signed in')
    expect(working).toBe(true)
    expect(sent).toEqual([undefined, '1.1800000000.12.nonce.mac:8258'])
  })

  it('stops after two solves and other errors pass through', async () => {
    let calls = 0
    const always = () => {
      calls++
      return Promise.reject(required('c', 1))
    }
    await expect(withPoW(always)).rejects.toMatchObject({ type: 'pow_required' })
    expect(calls).toBe(3)
    await expect(
      withPoW(() => Promise.reject(new ApiError(401, 'no', 'invalid_credentials'))),
    ).rejects.toMatchObject({ status: 401 })
  })
})

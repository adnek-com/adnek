import { afterEach, describe, expect, it } from 'vitest'
import { registerReauth, requestReauth, withReauth } from '@/features/iam/reauth'
import { ApiError, setApiErrorHandler, unwrap, unwrapEmpty } from './client'

const res = (status: number, error?: unknown, data?: unknown) =>
  Promise.resolve({ data, error, response: new Response(null, { status }) })

describe('API errors', () => {
  afterEach(() => setApiErrorHandler(() => {}))

  it('reach the app-wide handler from imperative calls too, with the problem type', async () => {
    const seen: ApiError[] = []
    setApiErrorHandler((e) => seen.push(e))
    await expect(unwrap(res(401, { type: 'sso_required', detail: 'use SSO' }))).rejects.toThrow(
      'use SSO',
    )
    await expect(unwrapEmpty(res(403, { detail: 'nope' }))).rejects.toBeInstanceOf(ApiError)
    expect(seen.map((e) => [e.status, e.type])).toEqual([
      [401, 'sso_required'],
      [403, undefined],
    ])
  })

  it('unwrapEmpty resolves a 204 without reporting anything', async () => {
    let calls = 0
    setApiErrorHandler(() => calls++)
    await expect(unwrapEmpty(res(204))).resolves.toBeUndefined()
    expect(calls).toBe(0)
  })

  it('one reauth prompt serves the handler and withReauth together', async () => {
    let asked = 0
    let answer: (ok: boolean) => void = () => {}
    const off = registerReauth(
      () =>
        new Promise<boolean>((r) => {
          asked++
          answer = r
        }),
    )
    let n = 0
    const call = () =>
      n++ === 0
        ? Promise.reject(new ApiError(401, 'confirm', 'reauth_required'))
        : Promise.resolve('ok')
    const both = Promise.all([requestReauth(), withReauth(call)])
    await new Promise((r) => setTimeout(r, 0)) // the dialog is open while withReauth sees the 401
    answer(true)
    const [fromHandler, result] = await both
    expect(fromHandler).toBe(true)
    expect(result).toBe('ok')
    expect(asked).toBe(1)
    off()
  })
})

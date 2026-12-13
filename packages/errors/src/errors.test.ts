// @vitest-environment jsdom
import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { AdnekErrorHandler } from './angular'
import { captureException } from './index'
import { AdnekErrorBoundary } from './react'
import { adnekHandleError } from './svelte'
import { AdnekVue, type VueApp } from './vue'

const w = window as unknown as { adnek?: (...a: unknown[]) => void }
let calls: unknown[][]
let broken = true
const Flaky = () => {
  if (broken) throw new TypeError('render failed')
  return createElement('p', null, 'fine')
}
const Boom = () => {
  throw new Error('boom')
}

beforeEach(() => {
  calls = []
  w.adnek = (...a) => calls.push(a)
  vi.spyOn(console, 'error').mockImplementation(() => {})
})
afterEach(() => {
  w.adnek = undefined
  vi.restoreAllMocks()
})

it('captureException calls window.adnek and does nothing without it', () => {
  const err = new Error('x')
  captureException(err, { props: { area: 'a' } })
  expect(calls).toEqual([['exception', err, { props: { area: 'a' } }]])
  w.adnek = undefined
  expect(() => captureException(err)).not.toThrow()
})

it('AdnekErrorBoundary reports a render error as unhandled, shows the fallback and resets', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  let reset = () => {}
  const el = document.createElement('div')
  const root = createRoot(el)
  await act(() =>
    root.render(
      createElement(
        AdnekErrorBoundary,
        {
          fallback: (p: { error: unknown; reset: () => void }) => {
            reset = p.reset
            return createElement('p', null, `oops: ${(p.error as Error).message}`)
          },
        },
        createElement(Flaky),
      ),
    ),
  )
  expect(el.textContent).toBe('oops: render failed')
  expect(calls).toEqual([['exception', expect.any(TypeError), { handled: false }]])
  broken = false
  await act(() => reset())
  expect(el.textContent).toBe('fine')
  root.unmount()
})

it('AdnekErrorBoundary takes an injected capture function', async () => {
  const capture = vi.fn()
  const el = document.createElement('div')
  const root = createRoot(el)
  await act(() =>
    root.render(
      createElement(AdnekErrorBoundary, { capture, fallback: 'down' }, createElement(Boom)),
    ),
  )
  expect(el.textContent).toBe('down')
  expect(capture).toHaveBeenCalledWith(expect.any(Error), { handled: false })
  expect(calls).toEqual([])
  root.unmount()
})

it('the Vue plugin reports, then chains the previous errorHandler or logs', () => {
  const prev = vi.fn()
  const app: VueApp = { config: { errorHandler: prev } }
  AdnekVue.install(app)
  const err = new Error('vue')
  app.config.errorHandler?.(err, null, 'render function')
  expect(calls).toEqual([['exception', err, { handled: false }]])
  expect(prev).toHaveBeenCalledWith(err, null, 'render function')

  const capture = vi.fn()
  const bare: VueApp = { config: {} }
  AdnekVue.install(bare, { capture })
  bare.config.errorHandler?.(err, null, 'setup function')
  expect(capture).toHaveBeenCalledWith(err, { handled: false })
  expect(console.error).toHaveBeenCalledWith(err)
})

it('the SvelteKit hook reports unexpected errors, not 404s, and calls your handler', () => {
  const handleError = adnekHandleError({
    handler: ({ status }: { error: unknown; status?: number }) => ({ message: `status ${status}` }),
  })
  const err = new Error('load failed')
  expect(handleError({ error: err, status: 500 })).toEqual({ message: 'status 500' })
  handleError({ error: new Error('Not found: /x'), status: 404 })
  expect(calls).toEqual([['exception', err, { handled: false }]])
  expect(adnekHandleError()({ error: err })).toBeUndefined()
})

it('the Angular ErrorHandler reports the rejection reason and logs the error', () => {
  const reason = new Error('in a promise')
  const wrapped = Object.assign(new Error('Uncaught (in promise): Error: in a promise'), {
    rejection: reason,
  })
  new AdnekErrorHandler().handleError(wrapped)
  expect(calls).toEqual([['exception', reason, { handled: false }]])
  expect(console.error).toHaveBeenCalledWith(wrapped)
  const capture = vi.fn()
  new AdnekErrorHandler(capture).handleError('plain')
  expect(capture).toHaveBeenCalledWith('plain', { handled: false })
})

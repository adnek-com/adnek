// adnek error capture (adnek-errors.js): uncaught errors, unhandled rejections and adnek('exception', …). adnek.js
// loads it only for data-errors="true" and buffers what happens before it arrives; it talks to the tracker through
// that buffer and the exception sender only (adnek-internal design/errors.md).

import { cleanProps } from './tracker'

type Err = { name?: unknown; message?: unknown; stack?: unknown; cause?: unknown; errors?: unknown }

// Errors that are not the site's: browser extensions (a frame anywhere), ResizeObserver loop notices, wallet and ad
// script redefinitions, autofill and Android WebView bridges.
// (-extension: covers chrome-, moz-, safari- and safari-web-extension://, masked-url: Safari's webkit-masked-url:.)
const NOISE =
  /-extension:|masked-url:|ResizeObserver loop|property:? '?(googletag|ethereum|solana)|Extension context inv|_AutofillCallback|Java object is gone/

// An error of any realm (instanceof fails across iframes): its tag, or a string message and stack.
export const isError = (x: unknown): x is Err =>
  /(Error|Exception)\]$/.test({}.toString.call(x)) ||
  (typeof (x as Err)?.message === 'string' && typeof (x as Err)?.stack === 'string')

const nameOf = (e: Err) => String(e.name || e.constructor?.name || 'Error').slice(0, 200)

// The stack of e (50 lines), then its cause and AggregateError children (max 10), each as "Caused by: <name>:
// <message>" and its own stack, 5 levels deep; seen breaks cycles.
const trace = (e: Err, seen: WeakSet<object>, d = 0): string => {
  seen.add(e)
  let s = `${e.stack || ''}`.split('\n', 50).join('\n')
  for (const c of [e.cause, ...(Array.isArray(e.errors) ? e.errors.slice(0, 10) : [])])
    if (d < 5 && isError(c) && !seen.has(c))
      s += `\nCaused by: ${nameOf(c)}: ${c.message}\n${trace(c, seen, d + 1)}`
  return s
}

// Error capture (data-errors): takes over the tracker's buffer q of uncaught error and unhandledrejection events and
// adnek('exception', error, {handled, props}) calls ([error, opts]), then gets each new one through q.push. send is
// the tracker's exception sender (after the first pageview; consent hold, debug mode and beacon like every event). An
// uncaught error is fatal ("unhandled"), a manual one only with handled: false. Noise is dropped; one event per name,
// message and first frame, at most 10 per page load (SPA navigations do not reset it).
export function errors(
  q: unknown[],
  send: (p: Record<string, unknown>) => void,
  release?: string,
  env?: string,
): void {
  const sent = new Set<string>()
  // ponytail: release (max 64) and env (max 32, a-z 0-9 _ -) are sent as given, env lower-cased; the collector checks.
  env = env?.toLowerCase()
  const take = (x: unknown) => {
    try {
      const m = Array.isArray(x)
      const ev = x as ErrorEvent & PromiseRejectionEvent
      const er = !m && ev.type === 'error'
      // An error event without an error: "Script error." of a cross-origin script loaded without
      // crossorigin="anonymous" (nothing to group), or not an ErrorEvent (resource load errors do not reach the
      // tracker's window listener anyway).
      if (er && ev.error == null) return
      const [e, o = {}] = (m ? x : [er ? ev.error : ev.reason]) as [
        unknown,
        { handled?: unknown; props?: object }?,
      ]
      const err = isError(e) ? e : 0
      const name = err ? nameOf(err) : m || er ? 'NonError' : 'UnhandledRejection'
      // A thrown non-error: its text, or the keys of an object (never its values); no stack (it would be ours).
      const message = err
        ? String(err.message)
        : e && typeof e === 'object'
          ? `Object with keys: ${Object.keys(e).join(', ')}`
          : String(e)
      const stack = err ? trace(err, new WeakSet()).slice(0, 16384) : ''
      if (NOISE.test(message + stack)) return
      const sig = name + message + stack.match(/.*:\d+:\d+/) // the first frame
      if (sent.has(sig) || sent.size > 9) return
      sent.add(sig)
      send({
        type: 'exception',
        name,
        stack: stack || undefined,
        release,
        env,
        props: cleanProps({ ...o.props, message, fatal: m && o.handled !== false ? '0' : '1' }),
      })
    } catch {
      // never break the host page (hostile getters)
    }
  }
  const early = q.splice(0)
  q.push = (...a) => {
    for (const x of a) take(x)
    return 0
  }
  q.push(...early)
}

// initErrors takes over the tracker's buffer (window.adnek.e, its sender x) with the snippet's data-release and data-env.
export function initErrors(): void {
  const data =
    (document.querySelector('script[data-site]') as HTMLScriptElement | null)?.dataset || {}
  const w = (
    window as unknown as { adnek?: { e?: unknown[]; x?: (p: Record<string, unknown>) => void } }
  ).adnek
  if (w?.e && w.x) errors(w.e, w.x, data.release, data.env) // the tracker sets e and x together
}

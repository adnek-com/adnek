// Form analytics (the forms feature, data-forms="true"), part of adnek-ext.js. Per <form> and page load: a view when
// the form first scrolls into view, a start at the first focus on (or input into) one of its fields, then a submit,
// or an abandon when the page is left or the form removed after a start. Submit and abandon carry, per field, the
// prop f.<field> = "ms,hesitation,focuses,corrections,invalid,position": time focused, ms from the first focus to the
// first input (empty without input), focus count, deletions, invalid events and position in the form; abandon also
// names the last field touched (last). A field is known by its name, id or label: values are never read. Forms and
// fields inside [data-adnek-ignore] are skipped.
// ponytail: only fields of a <form> element (form-less React inputs are not tracked) and at most 28 fields per form
// (the collector's 30 props); a wrapper attribute marking a form-like container is the upgrade.

type Cmd = (...a: unknown[]) => void
// ms, hesitation (-1: no input yet), focuses, corrections, invalid, position, focused since (0: not focused)
type Field = number[]
type Form = { n: string; at: number; s: number; f: Record<string, Field>; last: string }

const IGN = '[data-adnek-ignore]'
const FIELD = /^(INPUT|SELECT|TEXTAREA)$/
const SKIP = /^(hidden|submit|button|reset|image)$/

// The identity of a field: name, id, label or aria-label, as a prop key.
export function fieldName(el: HTMLInputElement): string {
  return (
    el.getAttribute('name') ||
    el.id ||
    el.labels?.[0]?.textContent?.trim() ||
    el.getAttribute('aria-label') ||
    ''
  )
    .replace(/[^\w.-]+/g, '_')
    .slice(0, 60)
}

// The identity of a form: data-adnek-form, id or name, else its position on the page.
export const formName = (f: HTMLFormElement): string =>
  (
    f.getAttribute('data-adnek-form') ||
    f.getAttribute('id') ||
    f.getAttribute('name') ||
    `form${[...document.forms].indexOf(f) + 1}`
  ).slice(0, 200)

export function forms(cmd: Cmd): void {
  const all = new Map<HTMLFormElement, Form>()
  const get = (f: HTMLFormElement) => {
    const F = all.get(f) || { n: formName(f), at: 0, s: 0, f: {}, last: '' }
    all.set(f, F)
    return F
  }
  const send = (F: Form, action: string, props?: Record<string, string>) =>
    cmd('form', F.n, {
      value: F.at && Math.round((Date.now() - F.at) / 100) / 10,
      props: { action, ...props },
    })
  // s: 0 new, 1 viewed, 2 started, 3 submitted or abandoned.
  const view = (F: Form) => {
    if (!F.s) {
      F.s = 1
      send(F, 'view')
    }
  }
  const start = (F: Form) => {
    view(F)
    if (F.s < 2) {
      F.s = 2
      F.at = Date.now()
      send(F, 'start')
    }
  }
  const end = (F: Form, action: string) => {
    if (F.s > 2) return
    start(F)
    F.s = 3
    const props: Record<string, string> = { last: F.last }
    for (const [k, v] of Object.entries(F.f)
      .sort((a, b) => a[1][5] - b[1][5])
      .slice(0, 28)) {
      if (v[6]) v[0] += Date.now() - v[6]
      props[`f.${k}`] = v
        .slice(0, 6)
        .map((x, i) => (i === 1 && x < 0 ? '' : Math.round(x)))
        .join()
    }
    send(F, action, props)
  }
  // The form state and field stats of an event's target, or nothing for elements that are no tracked field.
  const field = (e: Event, create = true): [Form, Field] | undefined => {
    const el = e.target as HTMLInputElement
    const f = el?.form
    if (!f || !FIELD.test(el.tagName) || SKIP.test(el.type) || el.closest(IGN) || f.closest(IGN))
      return
    const k = fieldName(el)
    const F = get(f)
    if (!k || (!F.f[k] && !create)) return
    F.f[k] ||= [0, -1, 0, 0, 0, [...f.elements].indexOf(el), 0]
    return [F, F.f[k]]
  }
  const touch = (e: Event, focus = true) => {
    const x = field(e)
    if (!x || x[0].s > 2) return
    const [F, v] = x
    start(F)
    v[2]++
    if (focus) v[6] = Date.now()
    F.last = fieldName(e.target as HTMLInputElement)
    return v
  }
  const on = (t: string, fn: (e: Event) => void) =>
    document.addEventListener(t, fn, { capture: true, passive: true })
  on('focusin', touch)
  on('focusout', (e) => {
    const v = field(e, false)?.[1]
    if (v?.[6]) {
      v[0] += Date.now() - v[6]
      v[6] = 0
    }
  })
  on('input', (e) => {
    // A click on a checkbox focuses nothing in Safari: the input is its touch.
    const v = field(e, false)?.[1]?.[6] ? field(e)?.[1] : touch(e, false)
    if (!v) return
    if (v[1] < 0) v[1] = Date.now() - (v[6] || Date.now())
    if ((e as InputEvent).inputType?.startsWith('delete')) v[3]++
  })
  // invalid does not bubble (capture only); it marks a submit attempt, so the form counts as started.
  on('invalid', (e) => {
    const x = field(e)
    if (x && x[0].s < 3) {
      start(x[0])
      x[1][4]++
    }
  })
  on('submit', (e) => {
    const f = e.target as HTMLFormElement
    if (!f.closest(IGN)) end(get(f), 'submit')
  })
  addEventListener('pagehide', () => {
    for (const F of all.values()) if (F.s === 2) end(F, 'abandon')
  })

  const io = new IntersectionObserver((es) => {
    for (const e of es) if (e.isIntersecting) view(get(e.target as HTMLFormElement))
  })
  let pending = false
  const scan = () => {
    pending = false
    for (const f of document.forms) if (!f.closest(IGN)) io.observe(f)
    // A form removed after a start (SPA navigation, a closed dialog) is abandoned.
    for (const [f, F] of all) {
      if (!f.isConnected) {
        if (F.s === 2) end(F, 'abandon')
        all.delete(f)
      }
    }
  }
  scan()
  new MutationObserver(() => {
    if (!pending) pending = !!setTimeout(scan, 500)
  }).observe(document.documentElement, { childList: true, subtree: true })
}

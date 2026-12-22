import { useState } from 'react'

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)

/**
 * State of an edit-in-place form over stored data (plugs into `useDirtyGroup`). Stored data may
 * change while the user types (refetch, a sibling section's save, another admin): untouched fields
 * follow it, edited fields keep the edit. After saving call `load(response)`, which also clears
 * write-only fields.
 */
export function useSavedForm<S, F extends object>(saved: S, toForm: (s: S) => F) {
  const base = toForm(saved)
  const [state, setState] = useState(() => ({ form: base, base }))
  if (!same(state.base, base)) {
    setState((s) => {
      const form = { ...base }
      for (const k of Object.keys(s.form) as (keyof F)[])
        if (!same(s.form[k], s.base[k])) form[k] = s.form[k]
      return { form, base }
    })
  }
  const keys = Object.keys(state.form) as (keyof F)[]
  return {
    form: state.form,
    /** The stored values, as form values. */
    stored: base,
    dirty: keys.some((k) => !same(state.form[k], base[k])),
    set: (patch: Partial<F>) => setState((s) => ({ ...s, form: { ...s.form, ...patch } })),
    reset: () => setState({ form: base, base }),
    load: (next: S) => {
      const form = toForm(next)
      setState({ form, base: form })
    },
  }
}

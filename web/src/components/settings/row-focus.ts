import { useRef } from 'react'

/* §5.2 (WCAG 2.4.3): where focus goes after a row's alert, sheet or create closes. Rows are
   DataTable rows (or anything carrying `data-row-id`). */

/** The row's focus target: the table row, or the list row's first control. */
export function rowEl(id: string | number, root: ParentNode = document): HTMLElement | null {
  const row = root.querySelector<HTMLElement>(`[data-row-id="${id}"]`)
  return row?.tagName === 'LI' ? row.querySelector<HTMLElement>('button, [tabindex]') : row
}

/** Focuses a row once it is rendered (after create the data is still refetching). */
export function focusRow(id: string | number, root: ParentNode = document, tries = 30) {
  const el = rowEl(id, root)
  if (el) el.focus()
  else if (tries > 0) requestAnimationFrame(() => focusRow(id, root, tries - 1))
}

/**
 * `mark(id)` when a row's dialog opens, `gone()` once the row is deleted, `focus(id)` for a new row;
 * pass `restore` as `onCloseAutoFocus`. After a delete the next row gets focus (else the previous
 * one, else the first button in `root`, the empty state's action). Without a plan: Radix's default.
 * `root` is optional: put it on a wrapper when the page holds more than one table.
 */
export function useRowFocus() {
  const root = useRef<HTMLDivElement>(null)
  const plan = useRef<{ row: string; next?: string; gone: boolean }>(undefined)
  const scope = (): ParentNode => root.current ?? document
  return {
    root,
    mark(id: string | number) {
      const row = scope().querySelector(`[data-row-id="${id}"]`)
      const sibling = row?.nextElementSibling ?? row?.previousElementSibling
      const next = sibling?.getAttribute('data-row-id') ?? undefined
      plan.current = { row: String(id), next, gone: false }
    },
    gone() {
      if (plan.current) plan.current.gone = true
    },
    focus(id: string | number) {
      plan.current = { row: String(id), gone: false }
    },
    clear() {
      plan.current = undefined
    },
    restore(e: Event) {
      const p = plan.current
      plan.current = undefined
      if (!p) return
      const id = p.gone ? p.next : p.row
      if (id) {
        e.preventDefault()
        focusRow(id, scope())
        return
      }
      const fallback = root.current?.querySelector<HTMLElement>('button')
      if (!fallback) return
      e.preventDefault()
      fallback.focus()
    },
  }
}

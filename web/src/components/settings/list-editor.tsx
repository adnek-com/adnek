import { Plus, X } from 'lucide-react'
import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button, IconButton } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

/** Pasted text → entries: one per line (also commas and semicolons), trimmed, blanks dropped. */
export const splitEntries = (text: string) =>
  text
    .split(/[\r\n,;]+/)
    .map((s) => s.trim())
    .filter(Boolean)

/** Non-empty entries, normalized, duplicates merged (first occurrence wins). */
export function cleanEntries(values: string[], normalize: (v: string) => string = (v) => v.trim()) {
  return [...new Set(values.map(normalize).filter(Boolean))]
}

interface Entry {
  key: number
  value: string
}

/**
 * settings.md §5.4 list editor (exclusions, allowed hosts): Dialog lg, one entry per row (input +
 * remove ✕), Add row, paste splits lines, per-entry validation, counter "3 of 100", duplicates
 * merged on save. Esc / Cancel with changes asks inline in the footer (never a second modal).
 */
export function ListEditor({
  open,
  onOpenChange,
  title,
  description,
  entryLabel,
  placeholder,
  values,
  max,
  validate,
  normalize,
  onSave,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Names the task: "Edit excluded IP addresses". */
  title: string
  description?: ReactNode
  /** Accessible name of each row input: "IP address 2". */
  entryLabel: string
  placeholder?: string
  values: string[]
  max: number
  /** Error text for an invalid entry (already trimmed), else undefined. */
  validate?: (value: string) => string | undefined
  normalize?: (value: string) => string
  /** Receives the cleaned list; a rejection shows its message in the dialog. */
  onSave: (values: string[]) => unknown
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open && (
        <Editor
          title={title}
          description={description}
          entryLabel={entryLabel}
          placeholder={placeholder}
          values={values}
          max={max}
          validate={validate}
          normalize={normalize}
          onSave={onSave}
          onClose={() => onOpenChange(false)}
        />
      )}
    </Dialog>
  )
}

function Editor({
  title,
  description,
  entryLabel,
  placeholder,
  values,
  max,
  validate,
  normalize = (v) => v.trim(),
  onSave,
  onClose,
}: {
  title: string
  description?: ReactNode
  entryLabel: string
  placeholder?: string
  values: string[]
  max: number
  validate?: (value: string) => string | undefined
  normalize?: (value: string) => string
  onSave: (values: string[]) => unknown
  onClose: () => void
}) {
  const id = useId()
  const next = useRef(0)
  const make = (value: string): Entry => ({ key: next.current++, value })
  const [rows, setRows] = useState<Entry[]>(() =>
    (values.length ? values : ['']).map((v) => make(v)),
  )
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [confirm, setConfirm] = useState(false)
  const [focusKey, setFocusKey] = useState<number>()
  const inputs = useRef(new Map<number, HTMLInputElement>())

  useEffect(() => {
    if (focusKey === undefined) return
    inputs.current.get(focusKey)?.focus()
    setFocusKey(undefined)
  }, [focusKey])

  const cleaned = cleanEntries(
    rows.map((r) => r.value),
    normalize,
  )
  const dirty = cleaned.join('\n') !== cleanEntries(values, normalize).join('\n')
  const errorOf = (v: string) => (v.trim() ? validate?.(normalize(v)) : undefined)
  const over = cleaned.length - max

  function update(key: number, value: string) {
    setError(undefined)
    setConfirm(false)
    setRows((rs) => rs.map((r) => (r.key === key ? { ...r, value } : r)))
  }
  function addAfter(key: number | undefined) {
    const row = make('')
    const i = key === undefined ? rows.length : rows.findIndex((r) => r.key === key) + 1
    setRows([...rows.slice(0, i), row, ...rows.slice(i)])
    setFocusKey(row.key)
  }
  function remove(key: number) {
    setConfirm(false)
    const i = rows.findIndex((r) => r.key === key)
    const left = rows.filter((r) => r.key !== key)
    const rest = left.length ? left : [make('')]
    setRows(rest)
    setFocusKey(rest[Math.min(i, rest.length - 1)]?.key)
  }
  /** Multi-line paste: the lines become rows after the current one (kept when it has text). */
  function paste(key: number, text: string): boolean {
    const parts = splitEntries(text)
    if (parts.length < 2) return false
    setConfirm(false)
    const i = rows.findIndex((r) => r.key === key)
    const current = rows[i]
    const head = current?.value.trim() ? [current] : []
    const added = parts.map((p) => make(p))
    setRows([...rows.slice(0, i), ...head, ...added, ...rows.slice(i + 1)])
    setFocusKey(added[added.length - 1]?.key)
    return true
  }

  async function save() {
    setTried(true)
    const bad = rows.find((r) => errorOf(r.value))
    if (bad) {
      inputs.current.get(bad.key)?.focus()
      return
    }
    if (over > 0) return
    setBusy(true)
    setError(undefined)
    try {
      await onSave(cleaned)
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const requestClose = () => (dirty && !confirm ? setConfirm(true) : onClose())

  return (
    <DialogContent
      size="lg"
      onEscapeKeyDown={(e) => {
        if (dirty && !confirm) {
          e.preventDefault()
          setConfirm(true)
        }
      }}
      onPointerDownOutside={(e) => {
        if (dirty) {
          e.preventDefault()
          setConfirm(true)
        }
      }}
      onKeyDown={(e) => {
        if (e.key.toLowerCase() === 's' && (e.metaKey || e.ctrlKey)) {
          e.preventDefault()
          void save()
        }
      }}
    >
      <form
        noValidate
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
      >
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          {description && <DialogDescription>{description}</DialogDescription>}
        </DialogHeader>
        {error && <Banner tone="danger">{error}</Banner>}
        <ul className="flex flex-col gap-2">
          {rows.map((r, i) => {
            const err = tried ? errorOf(r.value) : undefined
            const dup =
              r.value.trim() &&
              rows.findIndex((x) => normalize(x.value) === normalize(r.value)) !== i
            return (
              <li key={r.key} className="flex flex-col gap-1">
                <div className="flex items-center gap-2">
                  <Input
                    ref={(el) => {
                      if (el) inputs.current.set(r.key, el)
                      else inputs.current.delete(r.key)
                    }}
                    aria-label={`${entryLabel} ${i + 1}`}
                    aria-invalid={err ? true : undefined}
                    aria-describedby={err || dup ? `${id}-${r.key}-msg` : undefined}
                    value={r.value}
                    placeholder={placeholder}
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono"
                    onChange={(e) => update(r.key, e.target.value)}
                    onPaste={(e) => {
                      if (paste(r.key, e.clipboardData.getData('text'))) e.preventDefault()
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault()
                        addAfter(r.key)
                      }
                    }}
                  />
                  <IconButton
                    label={t('Remove {name}', {
                      name: r.value.trim() || t('{label} {n}', { label: entryLabel, n: i + 1 }),
                    })}
                    tooltip={false}
                    onClick={() => remove(r.key)}
                  >
                    <X aria-hidden="true" />
                  </IconButton>
                </div>
                {(err || dup) && (
                  <p
                    id={`${id}-${r.key}-msg`}
                    className={cn('text-callout', err ? 'text-danger' : 'text-fg-muted')}
                  >
                    {err ?? t('Duplicate: merged when you save.')}
                  </p>
                )}
              </li>
            )
          })}
        </ul>
        <div>
          <Button variant="ghost" onClick={() => addAfter(undefined)}>
            <Plus aria-hidden="true" />
            {t('Add row')}
          </Button>
        </div>
        <DialogFooter className="justify-between">
          {confirm ? (
            <>
              <p className="text-callout text-fg" role="status">
                {t('Discard your changes?')}
              </p>
              <div className="flex gap-3">
                <Button autoFocus onClick={() => setConfirm(false)}>
                  {t('Keep editing')}
                </Button>
                <Button variant="danger" onClick={onClose}>
                  {t('Discard')}
                </Button>
              </div>
            </>
          ) : (
            <>
              <p
                aria-live="polite"
                className={cn(
                  'text-callout tabular-nums',
                  over > 0 ? 'text-danger' : 'text-fg-muted',
                )}
              >
                {t('{length} of {max}', { length: cleaned.length, max })}
                {over > 0 && ` · ${t('remove {over} to save', { over })}`}
              </p>
              <div className="flex gap-3">
                <Button onClick={requestClose}>{t('Cancel')}</Button>
                <Button type="submit" variant="primary" loading={busy}>
                  {t('Save')}
                </Button>
              </div>
            </>
          )}
        </DialogFooter>
      </form>
    </DialogContent>
  )
}

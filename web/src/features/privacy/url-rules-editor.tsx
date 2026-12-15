import { Plus, X } from 'lucide-react'
import { useRef, useState } from 'react'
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
import { Field, Input } from '@/components/ui/input'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { rewriteURL, type URLRule } from './privacy-api'

/** Limits of the API (sites.MaxURLRules, maxURLRuleText). */
export const MAX_URL_RULES = 20
const MAX_TEXT = 200

interface Row extends URLRule {
  key: number
}

/**
 * Editor of a site's URL rewrite rules (settings.md §5.4 list editor with two inputs per row): pattern and
 * replacement, applied top to bottom, with a live preview of an example URL. The browser's regex engine stands in for
 * RE2 in the preview; the server checks every pattern on save and its message shows in the dialog.
 */
export function URLRulesEditor({
  rules,
  example,
  onSave,
  onClose,
}: {
  rules: URLRule[]
  /** Prefills the preview, e.g. https://<site domain>/. */
  example: string
  onSave: (rules: URLRule[]) => Promise<unknown>
  onClose: () => void
}) {
  const next = useRef(0)
  const make = (r: URLRule): Row => ({ ...r, key: next.current++ })
  const [rows, setRows] = useState<Row[]>(() =>
    (rules.length ? rules : [{ pattern: '', replacement: '' }]).map(make),
  )
  const [sample, setSample] = useState(example)
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  const cleaned = rows
    .filter((r) => r.pattern.trim() || r.replacement)
    .map(({ pattern, replacement }) => ({ pattern: pattern.trim(), replacement }))
  const errorOf = (r: URLRule) =>
    !r.pattern.trim() && r.replacement
      ? t('Enter a pattern.')
      : [...r.pattern.trim()].length > MAX_TEXT || [...r.replacement].length > MAX_TEXT
        ? t('Keep pattern and replacement to {max} characters each.', { max: MAX_TEXT })
        : undefined
  const over = cleaned.length - MAX_URL_RULES
  const preview = rewriteURL(sample, cleaned)

  const update = (key: number, patch: Partial<URLRule>) => {
    setError(undefined)
    setRows((rs) => rs.map((r) => (r.key === key ? { ...r, ...patch } : r)))
  }
  async function save() {
    setTried(true)
    if (rows.some(errorOf) || over > 0) return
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

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="lg">
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('Edit URL rewrite rules')}</DialogTitle>
            <DialogDescription>
              {t(
                'Each rule replaces what its pattern (a regular expression, RE2 syntax) matches in the path, query and fragment, top to bottom, before the URL is stored. Use it to merge pages with ids or names, e.g. ^/workouts/\\d+ becomes /workouts/:id. $1 inserts the first group.',
              )}
            </DialogDescription>
          </DialogHeader>
          {error && <Banner tone="danger">{error}</Banner>}
          <ol className="flex flex-col gap-2">
            {rows.map((r, i) => {
              const err = tried ? errorOf(r) : undefined
              return (
                <li key={r.key} className="flex flex-col gap-1">
                  <div className="flex items-center gap-2">
                    <Input
                      aria-label={t('Pattern {n}', { n: i + 1 })}
                      aria-invalid={err ? true : undefined}
                      value={r.pattern}
                      placeholder={t('e.g. {example}', { example: '^/workouts/\\d+' })}
                      autoComplete="off"
                      spellCheck={false}
                      className="font-mono"
                      onChange={(e) => update(r.key, { pattern: e.target.value })}
                    />
                    <Input
                      aria-label={t('Replacement {n}', { n: i + 1 })}
                      value={r.replacement}
                      placeholder={t('e.g. {example}', { example: '/workouts/:id' })}
                      autoComplete="off"
                      spellCheck={false}
                      className="font-mono"
                      onChange={(e) => update(r.key, { replacement: e.target.value })}
                    />
                    <IconButton
                      label={t('Remove rule {n}', { n: i + 1 })}
                      tooltip={false}
                      onClick={() =>
                        setRows((rs) =>
                          rs.length > 1
                            ? rs.filter((x) => x.key !== r.key)
                            : [make({ pattern: '', replacement: '' })],
                        )
                      }
                    >
                      <X aria-hidden="true" />
                    </IconButton>
                  </div>
                  {err && <p className="text-callout text-danger">{err}</p>}
                </li>
              )
            })}
          </ol>
          <div>
            <Button
              variant="ghost"
              onClick={() => setRows((rs) => [...rs, make({ pattern: '', replacement: '' })])}
            >
              <Plus aria-hidden="true" />
              {t('Add rule')}
            </Button>
          </div>
          <Field
            label={t('Preview')}
            helper={
              preview.skipped > 0
                ? t(
                    'The preview skips patterns your browser cannot read; adnek checks them when you save.',
                  )
                : t('Enter a page URL to see how it is stored.')
            }
          >
            <Input
              value={sample}
              autoComplete="off"
              spellCheck={false}
              className="font-mono"
              onChange={(e) => setSample(e.target.value)}
            />
          </Field>
          <p className="text-callout text-fg-muted" aria-live="polite">
            {t('Stored as')}{' '}
            <code className="break-all rounded-sm bg-subtle px-1.5 py-0.5 font-mono text-caption text-fg">
              {preview.url}
            </code>
          </p>
          <DialogFooter className="justify-between">
            <p
              aria-live="polite"
              className={cn(
                'text-callout tabular-nums',
                over > 0 ? 'text-danger' : 'text-fg-muted',
              )}
            >
              {t('{length} of {max}', { length: cleaned.length, max: MAX_URL_RULES })}
              {over > 0 && ` · ${t('remove {over} to save', { over })}`}
            </p>
            <div className="flex gap-3">
              <Button onClick={onClose}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {t('Save')}
              </Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

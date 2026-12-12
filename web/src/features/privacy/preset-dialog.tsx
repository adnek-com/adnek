import { useId, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { errorText } from '@/features/iam/api'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { type CompliancePreset, presetChanges } from './gdpr-api'
import type { Privacy } from './privacy-api'

/**
 * pick a preset, see exactly what changes on this site, then apply. Shortening
 * retention is said here (no second alert).
 */
export function PresetDialog({
  saved,
  presets,
  onApply,
  onClose,
}: {
  saved: Privacy
  presets: CompliancePreset[]
  onApply: (id: CompliancePreset['id']) => Promise<unknown>
  onClose: () => void
}) {
  const current = presets.find((p) => p.id === saved.preset)
  const [picked, setPicked] = useState(current?.id ?? presets[0]?.id)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const name = useId()
  const preset = presets.find((p) => p.id === picked)
  const changes = preset ? presetChanges(saved, preset) : []
  const target = preset?.settings.retention_months ?? 0
  const shortens = target !== 0 && (saved.retention_months === 0 || target < saved.retention_months)

  async function apply() {
    if (!preset) return
    setBusy(true)
    setError(undefined)
    try {
      await onApply(preset.id)
      onClose()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{t('Compliance preset')}</DialogTitle>
          <DialogDescription>
            {t(
              'A preset sets retention, consent, location and visitor signals together. Changing one of them later makes the site Custom.',
            )}
          </DialogDescription>
        </DialogHeader>
        {error && <Banner tone="danger">{t('Couldn’t apply: {error}', { error })}</Banner>}
        <fieldset className="flex flex-col overflow-clip rounded-lg border">
          <legend className="sr-only">{t('Preset')}</legend>
          {presets.map((p) => (
            <label
              key={p.id}
              className={cn(
                'flex cursor-pointer items-start gap-3 border-t px-(--card-p) py-2.5 first-of-type:border-t-0 hover:bg-muted',
                p.id === picked && 'bg-muted',
              )}
            >
              <input
                type="radio"
                name={name}
                value={p.id}
                checked={p.id === picked}
                onChange={() => setPicked(p.id)}
                className="mt-1 accent-(--fg)"
              />
              <span className="flex min-w-0 flex-col">
                <span className="text-body font-medium text-fg">
                  {p.name}
                  {p.id === saved.preset && (
                    <span className="font-normal text-fg-muted"> {t('· current')}</span>
                  )}
                </span>
                <span className="text-callout text-fg-muted">{p.summary}</span>
              </span>
            </label>
          ))}
        </fieldset>
        {preset && (
          <div className="grid gap-4 sm:grid-cols-2">
            <section className="flex flex-col gap-2 sm:col-span-2">
              <h3 className="text-headline text-fg-muted">{t('What changes on this site')}</h3>
              {changes.length ? (
                <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-1 text-callout">
                  {changes.map((c) => (
                    <div key={c.label} className="contents">
                      <dt className="text-fg-subtle">{c.label}</dt>
                      <dd className="text-fg">
                        <span className="text-fg-muted">{c.from}</span> → {c.to}
                      </dd>
                    </div>
                  ))}
                </dl>
              ) : (
                <p className="text-callout text-fg-muted">{t('Nothing changes.')}</p>
              )}
              {shortens && (
                <p className="text-callout text-danger">
                  {t(
                    'Data older than {target} months is deleted within a day. This can’t be undone.',
                    { target },
                  )}
                </p>
              )}
            </section>
            <List title={t('adnek guarantees')} items={preset.guarantees} />
            <List title={t('Your part')} items={preset.caveats} />
          </div>
        )}
        <DialogFooter>
          <p className="mr-auto self-center text-caption text-fg-subtle">
            {t('Not legal advice.')}
          </p>
          <Button onClick={onClose} disabled={busy}>
            {t('Cancel')}
          </Button>
          <Button variant="primary" onClick={apply} loading={busy} disabled={!changes.length}>
            {t('Apply preset')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function List({ title, items }: { title: string; items: string[] }) {
  return (
    <section className="flex flex-col gap-1">
      <h3 className="text-headline text-fg-muted">{title}</h3>
      <ul className="list-disc pl-4 text-callout text-fg">
        {items.map((i) => (
          <li key={i}>{i}</li>
        ))}
      </ul>
    </section>
  )
}

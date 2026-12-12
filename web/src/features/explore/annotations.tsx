import { useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { errorText } from '@/features/iam/api'
import type { Period } from '@/lib/dates'
import { formatDay } from '@/lib/format'
import { t } from '@/lib/i18n'
import { type Annotation, useDeleteAnnotation, useSaveAnnotation } from './explore-api'

/** The notes active on day (YYYY-MM-DD): single days and ranges that include it. */
export function notesOn(list: Annotation[] | undefined, day: string): Annotation[] {
  return (list ?? []).filter((a) => a.day <= day && (a.end_day || a.day) >= day)
}

/**
 * Chart card header control: "Notes · n" opens the period's notes with
 * add, edit and delete inline. Quiet ghost button; the markers on the plot are drawn by the chart.
 */
export function AnnotationsButton({
  siteId,
  period,
  today,
  notes,
}: {
  siteId: number
  period: Period
  today: string
  notes: Annotation[]
}) {
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<Annotation | 'new' | null>(null)
  const del = useDeleteAnnotation()
  return (
    <Popover
      open={open}
      onOpenChange={(o) => {
        setOpen(o)
        if (!o) setEditing(null)
      }}
    >
      <PopoverTrigger asChild>
        <Button variant="ghost" size="sm">
          {t('Notes')}
          {notes.length ? ` · ${notes.length}` : ''}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="flex w-96 max-w-[calc(100vw-2rem)] flex-col gap-3 p-3">
        {editing ? (
          <NoteForm
            siteId={siteId}
            note={editing === 'new' ? undefined : editing}
            defaultDay={period.to > today ? today : period.to}
            onDone={() => setEditing(null)}
          />
        ) : (
          <>
            <div className="flex items-center justify-between">
              <p className="text-headline text-fg">{t('Notes in this period')}</p>
              <Button size="sm" onClick={() => setEditing('new')}>
                {t('Add note')}
              </Button>
            </div>
            {notes.length === 0 ? (
              <p className="text-callout text-fg-muted">
                {t(
                  'None yet. Mark deploys, campaigns or outages so changes in the numbers have a reason.',
                )}
              </p>
            ) : (
              <ul className="flex max-h-80 flex-col divide-y overflow-y-auto">
                {notes.map((a) => (
                  <li key={a.id} className="flex flex-col gap-0.5 py-2">
                    <span className="text-caption text-fg-subtle tabular-nums">
                      {formatDay(a.day, 'tooltip')}
                      {a.end_day ? ` – ${formatDay(a.end_day, 'tooltip')}` : ''}
                      {a.author ? ` · ${a.author}` : ''}
                      {a.visibility === 'private' ? t(' · only you') : ''}
                    </span>
                    <span className="text-body break-words text-fg">{a.note}</span>
                    {a.editable && (
                      <span className="flex gap-3">
                        <Button variant="link" onClick={() => setEditing(a)}>
                          {t('Edit')}
                        </Button>
                        <Button
                          variant="link"
                          className="text-danger"
                          onClick={() => del.mutate(a.id)}
                        >
                          {t('Delete')}
                        </Button>
                      </span>
                    )}
                  </li>
                ))}
              </ul>
            )}
            {del.isError && <Banner tone="danger">{errorText(del.error)}</Banner>}
          </>
        )}
      </PopoverContent>
    </Popover>
  )
}

function NoteForm({
  siteId,
  note,
  defaultDay,
  onDone,
}: {
  siteId: number
  note?: Annotation
  defaultDay: string
  onDone: () => void
}) {
  const save = useSaveAnnotation()
  const [day, setDay] = useState(note?.day ?? defaultDay)
  const [endDay, setEndDay] = useState(note?.end_day ?? '')
  const [text, setText] = useState(note?.note ?? '')
  const [onlyMe, setOnlyMe] = useState(note?.visibility === 'private')
  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!text.trim() || !day) return
    try {
      await save.mutateAsync({
        id: note?.id,
        site_id: siteId,
        day,
        ...(endDay ? { end_day: endDay } : {}),
        note: text.trim(),
        visibility: onlyMe ? 'private' : 'org',
      })
      onDone()
    } catch {
      // shown in the banner below
    }
  }
  return (
    <form onSubmit={submit} className="flex flex-col gap-3" noValidate>
      <p className="text-headline text-fg">{note ? t('Edit note') : t('Add note')}</p>
      <div className="grid grid-cols-2 gap-3">
        <Field label={t('Day')}>
          <Input type="date" value={day} onChange={(e) => setDay(e.target.value)} required />
        </Field>
        <Field label={t('Until')} helper={t('Optional, for a range.')}>
          <Input type="date" value={endDay} min={day} onChange={(e) => setEndDay(e.target.value)} />
        </Field>
      </div>
      <Field label={t('Note')}>
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          maxLength={500}
          placeholder={t('e.g. Deployed new checkout')}
          autoFocus
        />
      </Field>
      <label className="flex items-center gap-2 text-body text-fg">
        <input type="checkbox" checked={onlyMe} onChange={(e) => setOnlyMe(e.target.checked)} />
        {t('Only visible to me')}
      </label>
      {save.isError && <Banner tone="danger">{errorText(save.error)}</Banner>}
      <div className="flex justify-end gap-2">
        <Button type="button" size="sm" onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type="submit"
          size="sm"
          variant="primary"
          loading={save.isPending}
          disabled={!text.trim()}
        >
          {t('Save note')}
        </Button>
      </div>
    </form>
  )
}

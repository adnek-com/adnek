import { useMutation } from '@tanstack/react-query'
import { AlertCircle } from 'lucide-react'
import { useId, useState } from 'react'
import {
  Aside,
  DangerButton,
  FactList,
  FormPage,
  Group,
  NoAccess,
  Row,
} from '@/components/settings/page'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { errorText, useMe } from '@/features/iam/api'
import { ReauthGate } from '@/features/iam/reauth-dialog'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import type { Site } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { ymd } from '@/lib/dates'
import { countryName, formatCount, formatDay } from '@/lib/format'
import { t } from '@/lib/i18n'
import {
  deleteSubject,
  exportSubject,
  findSubject,
  SUBJECT_KINDS,
  type Subject,
  type SubjectQuery,
} from './gdpr-api'

type Visit = components['schemas']['Visit']

/**
 * Site › GDPR tools: find one person's visits by visitor ID, user ID or a
 * custom property, export them (JSON, CSV) or delete them (typed confirmation + step-up). Every call
 * is audited server-side.
 */
export function GdprPane() {
  const site = useCurrentSite()
  const me = useMe()
  const can = useMayManage('privacy:gdpr')
  if (!site) {
    return (
      <FormPage title={t('GDPR tools')}>
        <EmptyState size="page" title={t('No websites or apps yet')} />
      </FormPage>
    )
  }
  if (!can) {
    const session = me.data?.credential_type === 'session'
    return (
      <FormPage title={t('GDPR tools')}>
        <NoAccess
          pane={t('GDPR tools')}
          reason={session ? t('the owner or admin role') : t('a browser sign-in')}
          signIn={!session}
        />
      </FormPage>
    )
  }
  return <GdprContent site={site} />
}

function GdprContent({ site }: { site: Site }) {
  const [by, setBy] = useState<SubjectQuery['by']>('visitor_id')
  const [dimension, setDimension] = useState('props.')
  const [value, setValue] = useState('')
  // The query the shown result belongs to: export and delete always use it, not the edited inputs.
  const [asked, setAsked] = useState<SubjectQuery>()
  const [confirming, setConfirming] = useState(false)
  const kind = SUBJECT_KINDS.find((k) => k.value === by)
  const helpId = useId()

  const search = useMutation({ mutationFn: (q: SubjectQuery) => findSubject(site.id, q) })
  const download = useMutation({
    mutationFn: (format: 'json' | 'csv') => exportSubject(site.id, asked as SubjectQuery, format),
    onError: (e) =>
      toast({
        title: t('Couldn’t export: {errorText}', { errorText: errorText(e) }),
        tone: 'error',
      }),
  })

  function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!value.trim() || search.isPending) return
    const q: SubjectQuery = {
      by,
      value: value.trim(),
      ...(by === 'dimension' ? { dimension: dimension.trim() } : {}),
    }
    setAsked(q)
    search.mutate(q)
  }

  const result = search.data
  return (
    <FormPage
      title={t('GDPR tools')}
      lede={t('Find, export and delete one person’s data on {name}.', { name: site.name })}
      aside={<HowItWorks />}
    >
      <Group title={t('Find a person')}>
        <form onSubmit={submit}>
          <Row label={t('Search by')} stacked>
            <div className="flex flex-wrap items-center gap-2">
              <Select
                aria-label={t('Search by')}
                value={by}
                onValueChange={(v) => setBy(v as SubjectQuery['by'])}
                options={SUBJECT_KINDS.map((k) => ({ value: k.value, label: k.label }))}
                className="w-44"
              />
              {by === 'dimension' && (
                <Input
                  aria-label={t('Property or dimension')}
                  value={dimension}
                  onChange={(e) => setDimension(e.target.value)}
                  placeholder="props.customer_id"
                  className="w-44 font-mono"
                  spellCheck={false}
                />
              )}
              <Input
                aria-label={by === 'dimension' ? t('Value') : kind?.label}
                aria-describedby={helpId}
                value={value}
                onChange={(e) => setValue(e.target.value)}
                placeholder={
                  by === 'visitor_id'
                    ? '3f9c2a7b1e4d5c60'
                    : by === 'user_id'
                      ? 'customer-1042'
                      : t('Value')
                }
                className="min-w-0 flex-1 basis-48 font-mono"
                autoComplete="off"
                spellCheck={false}
              />
              <Button type="submit" loading={search.isPending} disabled={!value.trim()}>
                {t('Find visits')}
              </Button>
            </div>
            <p id={helpId} className="text-callout text-fg-muted">
              {kind?.help}
            </p>
          </Row>
        </form>
      </Group>

      {search.isError && (
        <Banner tone="danger">
          {t('Couldn’t search: {errorText}', { errorText: errorText(search.error) })}
        </Banner>
      )}
      {result && asked && (
        <Result
          site={site}
          result={result}
          exporting={download.isPending ? download.variables : undefined}
          onExport={(f) => download.mutate(f)}
          onDelete={() => setConfirming(true)}
        />
      )}
      {confirming && result && asked && (
        <DeleteDialog
          site={site}
          query={asked}
          visits={result.visit_count}
          onClose={() => setConfirming(false)}
          onDeleted={() => {
            setConfirming(false)
            search.reset()
            setAsked(undefined)
          }}
        />
      )}
    </FormPage>
  )
}

function Result({
  site,
  result,
  exporting,
  onExport,
  onDelete,
}: {
  site: Site
  result: Subject
  exporting?: 'json' | 'csv'
  onExport: (f: 'json' | 'csv') => void
  onDelete: () => void
}) {
  const n = result.visit_count
  const title =
    n === 0
      ? t('No visits match')
      : n === 1
        ? t('{n} visit · {event_count} {value}', {
            n: formatCount(n),
            event_count: formatCount(result.event_count),
            value: result.event_count === 1 ? 'action' : 'actions',
          })
        : t('{n} visits · {event_count} {value}', {
            n: formatCount(n),
            event_count: formatCount(result.event_count),
            value: result.event_count === 1 ? 'action' : 'actions',
          })
  if (n === 0) {
    return (
      <Group title={t('Result')}>
        <EmptyState size="inline" title={t('No visits match.')}>
          {t('IP addresses are never stored, so they can’t be searched.')}
        </EmptyState>
      </Group>
    )
  }
  if (result.truncated) {
    return (
      <Banner tone="warning">
        {t(
          'More than {count} visits match, so this isn’t one person’s identifier. Narrow the search.',
          { count: formatCount(5000) },
        )}
      </Banner>
    )
  }
  const tz = site.timezone
  const columns: DataTableColumn<Visit>[] = [
    {
      id: 'start',
      header: t('Date'),
      kind: 'dimension',
      sortable: false,
      className: 'w-32',
      value: (v) => v.start,
      render: (v) => formatDay(ymd(new Date(v.start), tz), 'medium'),
    },
    {
      id: 'entry',
      header: t('Entry page'),
      kind: 'dimension',
      sortable: false,
      value: (v) => v.entry_page,
      title: (v) => v.entry_page,
    },
    {
      id: 'place',
      header: t('Location'),
      kind: 'dimension',
      sortable: false,
      className: 'max-md:hidden',
      value: (v) => [v.city, v.country && countryName(v.country)].filter(Boolean).join(', '),
    },
    {
      id: 'actions',
      header: t('Actions'),
      kind: 'metric',
      sortable: false,
      className: 'w-20',
      value: (v) => v.actions,
      render: (v) => formatCount(v.actions),
    },
  ]
  return (
    <Group
      title={t('Matching visits')}
      footer={
        n > result.visits.length
          ? t('The latest {length} visits are listed; export and delete cover all {n}.', {
              length: formatCount(result.visits.length),
              n: formatCount(n),
            })
          : undefined
      }
    >
      <Row
        label={title}
        description={t('Exports hold every action and ecommerce line of these visits.')}
      >
        <span className="flex flex-wrap justify-end gap-2">
          <Button loading={exporting === 'json'} onClick={() => onExport('json')}>
            {t('Export JSON')}
          </Button>
          <Button loading={exporting === 'csv'} onClick={() => onExport('csv')}>
            {t('Export CSV')}
          </Button>
          <DangerButton aria-haspopup="dialog" onClick={onDelete}>
            {t('Delete…')}
          </DangerButton>
        </span>
      </Row>
      <DataTable
        caption={t('Matching visits')}
        columns={columns}
        rows={result.visits}
        rowId={(v) => v.id}
        sort={{ id: 'start', desc: true }}
        onSortChange={() => {}}
        rowHeight="single"
        stickyClassName=""
      />
    </Group>
  )
}

function DeleteDialog({
  site,
  query,
  visits,
  onClose,
  onDeleted,
}: {
  site: Site
  query: SubjectQuery
  visits: number
  onClose: () => void
  onDeleted: () => void
}) {
  const [typed, setTyped] = useState('')
  const hint = useId()
  const matches = typed.trim() === String(visits)
  const remove = useMutation({
    mutationFn: () => deleteSubject(site.id, query, visits),
    onSuccess: (r) => {
      toast({
        title:
          r.deleted_visits === 1
            ? t('{deleted_visits} visit deleted', { deleted_visits: formatCount(r.deleted_visits) })
            : t('{deleted_visits} visits deleted', {
                deleted_visits: formatCount(r.deleted_visits),
              }),
        tone: 'success',
      })
      onDeleted()
    },
  })
  const failed =
    remove.error && (remove.error as { type?: string }).type !== 'reauth_cancelled'
      ? errorText(remove.error)
      : undefined
  const noun = visits === 1 ? t('visit') : t('visits')
  return (
    <Dialog open onOpenChange={(o) => !o && !remove.isPending && onClose()}>
      <DialogContent role="alertdialog" aria-describedby={hint}>
        <ReauthGate>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              if (matches && !remove.isPending) remove.mutate()
            }}
            className="flex flex-col gap-4"
          >
            <DialogHeader>
              <DialogTitle>
                {t('Delete {visits} {noun}?', { visits: formatCount(visits), noun })}
              </DialogTitle>
              <DialogDescription id={hint}>
                {t(
                  'Every action, visit and ecommerce line of these {noun} on {name} is erased. Reports stop counting them at once. The audit log keeps a record without the identifier. This can’t be undone.',
                  { noun, name: site.name },
                )}
              </DialogDescription>
            </DialogHeader>
            {failed && (
              <p role="alert" className="flex items-start gap-1.5 text-callout text-danger">
                <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
                {failed}
              </p>
            )}
            <Field label={t('Type “{visits}” to confirm', { visits })}>
              <Input
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                inputMode="numeric"
                autoComplete="off"
                autoFocus
              />
            </Field>
            <DialogFooter>
              <Button onClick={onClose} disabled={remove.isPending}>
                {t('Cancel')}
              </Button>
              <Button type="submit" variant="danger" disabled={!matches} loading={remove.isPending}>
                {t('Delete {noun}', { noun })}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

function HowItWorks() {
  return (
    <Aside title={t('How it works')}>
      <FactList
        facts={[
          { label: t('Searches'), value: t('All stored data') },
          { label: t('Exports'), value: t('JSON or CSV') },
          { label: t('Audit log'), value: t('Every search, export, delete') },
        ]}
      />
      <p className="text-callout text-fg-muted">
        {t(
          'IP addresses are never stored, so they can’t be searched. Cookieless visits carry no ID of the person; they are found only through a user ID or a property your website or app sent.',
        )}
      </p>
    </Aside>
  )
}

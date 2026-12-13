import { useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { FormPage, Group, Row, Value } from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { Combobox } from '@/components/ui/combobox'
import { DataTable } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { toast } from '@/components/ui/toast'
import { errorText, useCurrentOrg } from '@/features/iam/api'
import { useSite } from '@/features/report/site-context'
import { type Site, toRecords, useSites, useStats } from '@/lib/api/client'
import { trackedSites } from '@/lib/features'
import { formatMetric } from '@/lib/format'
import { t } from '@/lib/i18n'
import { toFraction, useMetricInfo } from '@/lib/metrics'
import { timeZoneOptions, useSaveGroup } from './sites-api'

/** The websites and apps a group may contain: no groups in groups. */
const tracked = trackedSites<Site>

/** What a group shows where a website or app shows its domain: "Group · 3 websites and apps". */
export const siteCaption = (s: Site) =>
  s.kind === 'group'
    ? t('Group · {count} websites and apps', { count: s.site_ids?.length ?? 0 })
    : s.domain

/** Checkbox list of the organization's websites and apps (the group's organization). */
function MembersField({
  orgId,
  value,
  onChange,
  bare = false,
}: {
  orgId: number
  value: number[]
  onChange: (v: number[]) => void
  /** Inside a settings Row, which already names the field. */
  bare?: boolean
}) {
  const sites = tracked(useSites().data).filter((s) => s.org_id === orgId)
  return (
    <fieldset className="flex flex-col gap-1.5">
      <legend className={bare ? 'sr-only' : 'mb-1.5 text-headline text-fg'}>
        {t('Websites and apps')}
      </legend>
      <ul className="flex max-h-64 flex-col overflow-y-auto rounded-md border">
        {sites.map((s) => (
          <li key={s.id} className="border-b last:border-b-0">
            <label className="flex min-h-11 items-center gap-3 px-3 text-body">
              <input
                type="checkbox"
                checked={value.includes(s.id)}
                onChange={(e) =>
                  onChange(e.target.checked ? [...value, s.id] : value.filter((id) => id !== s.id))
                }
              />
              <span className="flex min-w-0 flex-col">
                <span className="truncate text-fg">{s.name}</span>
                <span className="truncate text-callout text-fg-muted">{s.domain}</span>
              </span>
            </label>
          </li>
        ))}
      </ul>
      <p className="text-callout text-fg-muted">
        {t(
          "At least 2. Days follow the group's time zone; revenue adds up only across websites and apps with the same currency.",
        )}
      </p>
    </fieldset>
  )
}

/** Whether "New group" applies: the organization has at least two websites or apps. */
export const canGroup = (sites: Site[] | undefined) => tracked(sites).length >= 2

/** All websites and apps › "New group" (the switcher has "New group…" too). */
export function NewGroupButton() {
  const [open, setOpen] = useState(false)
  if (!canGroup(useSites().data)) return null
  return (
    <>
      <Button onClick={() => setOpen(true)}>{t('New group')}</Button>
      <NewGroupDialog open={open} onOpenChange={setOpen} />
    </>
  )
}

/** Name and members; time zone and currency default to the first member. */
export function NewGroupDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open && <NewGroupForm onDone={() => onOpenChange(false)} />}
    </Dialog>
  )
}

function NewGroupForm({ onDone }: { onDone: () => void }) {
  const navigate = useNavigate()
  const save = useSaveGroup()
  const sites = tracked(useSites().data)
  const orgId = useCurrentOrg()?.id ?? sites[0]?.org_id ?? 0
  const [name, setName] = useState('')
  const [members, setMembers] = useState<number[]>([])
  const ok = name.trim() !== '' && members.length >= 2
  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!ok) return
    try {
      const r = await save.mutateAsync({ org_id: orgId, name: name.trim(), site_ids: members })
      toast({ title: t('Group “{name}” created', { name: r.name }), tone: 'success' })
      onDone()
      navigate({ to: '/sites/$siteId', params: { siteId: String(r.id) } })
    } catch {
      // shown in the banner below
    }
  }
  return (
    <DialogContent>
      <DialogHeader>
        <DialogTitle>{t('New group')}</DialogTitle>
        <DialogDescription>
          {t('One set of reports for several websites and apps. Nothing is tracked twice.')}
        </DialogDescription>
      </DialogHeader>
      <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
        <Field label={t('Name')}>
          <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoFocus />
        </Field>
        <MembersField orgId={orgId} value={members} onChange={setMembers} />
        {save.isError && <Banner tone="danger">{errorText(save.error)}</Banner>}
        <DialogFooter>
          <Button type="button" onClick={onDone}>
            {t('Cancel')}
          </Button>
          <Button type="submit" variant="primary" loading={save.isPending} disabled={!ok}>
            {t('Create group')}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  )
}

/**
 * Settings › General of a group: name, time zone and members (no domain, no data collection).
 * `danger` is the delete zone (deleting a group keeps its websites, apps and their data).
 */
export function GroupGeneralPane({
  site,
  canManage,
  danger,
}: {
  site: Site
  canManage: boolean
  danger?: React.ReactNode
}) {
  const save = useSaveGroup()
  const stored = {
    name: site.name,
    timezone: site.timezone || 'UTC',
    members: site.site_ids ?? [],
  }
  const [form, setForm] = useState(stored)
  const sameMembers =
    form.members.length === stored.members.length &&
    form.members.every((m) => stored.members.includes(m))
  const dirty = form.name !== stored.name || form.timezone !== stored.timezone || !sameMembers
  const invalid = form.name.trim() === '' || form.members.length < 2
  const group = useDirtyGroup(t('Group'), {
    dirty,
    invalid,
    saving: save.isPending,
    onDiscard: () => {
      save.reset()
      setForm(stored)
    },
    onSave: async () => {
      try {
        await save.mutateAsync({
          id: site.id,
          name: form.name.trim(),
          timezone: form.timezone,
          site_ids: form.members,
        })
        toast({ title: t('Changes saved'), tone: 'success' })
      } catch {
        // shown in the banner
      }
    },
  })
  const names = new Map(tracked(useSites().data).map((s) => [s.id, s.name] as const))
  return (
    <FormPage
      title={t('General')}
      readOnly={!canManage}
      banner={save.isError && <Banner tone="danger">{errorText(save.error)}</Banner>}
    >
      <Group id="group-details" title={t('Group')}>
        {canManage ? (
          <>
            <Row label={t('Name')}>
              <Input
                aria-label={t('Name')}
                value={form.name}
                onChange={(e) => setForm({ ...form, name: e.target.value })}
                maxLength={100}
                className="w-72 max-w-full"
              />
            </Row>
            <Row
              label={t('Time zone')}
              description={t('Day boundaries of every report, for all its websites and apps.')}
            >
              <Combobox
                label={t('Time zone')}
                value={form.timezone}
                onValueChange={(timezone) => setForm({ ...form, timezone })}
                options={timeZoneOptions(stored.timezone)}
                searchPlaceholder={t('Find a time zone…')}
                className="w-72 max-w-full"
              />
            </Row>
            <Row label={t('Websites and apps')} stacked>
              <MembersField
                orgId={site.org_id}
                value={form.members}
                onChange={(members) => setForm({ ...form, members })}
                bare
              />
            </Row>
            <GroupSaveActions group={group} />
          </>
        ) : (
          <>
            <Row label={t('Name')}>
              <Value>{site.name}</Value>
            </Row>
            <Row label={t('Time zone')}>
              <Value>{stored.timezone.replaceAll('_', ' ')}</Value>
            </Row>
            <Row label={t('Websites and apps')}>
              <Value>{stored.members.map((id) => names.get(id) ?? `#${id}`).join(', ')}</Value>
            </Row>
          </>
        )}
      </Group>
      {danger}
    </FormPage>
  )
}

const PORTFOLIO = ['visitors', 'visits', 'pageviews', 'bounce_rate']

/** A group's Overview starts with its websites and apps side by side. */
export function GroupSitesCard() {
  const { site, sites, base, period } = useSite()
  const info = useMetricInfo()
  const navigate = useNavigate()
  const q = useStats({ ...base, ...period, metrics: PORTFOLIO, dimensions: ['site'], totals: true })
  const names = new Map(sites.map((s) => [String(s.id), s.name] as const))
  const rows = q.data ? toRecords(q.data) : []
  const totals = q.data?.totals
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Websites and apps')}</CardTitle>
      </CardHeader>
      <DataTable
        caption={t('Websites and apps of {name}', { name: site.name })}
        rows={rows}
        rowId={(r) => String(r.site)}
        loading={q.isPending}
        error={q.isError ? q.error.message : undefined}
        onRetry={() => q.refetch()}
        onRowActivate={(r) =>
          navigate({ to: '/sites/$siteId', params: { siteId: String(r.site) } })
        }
        columns={[
          {
            id: 'site',
            header: t('Website or app'),
            kind: 'dimension',
            value: (r) => names.get(String(r.site)) ?? String(r.site),
          },
          ...PORTFOLIO.map((m) => ({
            id: m,
            header: info(m).label,
            kind: 'metric' as const,
            value: (r: Record<string, unknown>) => Number(r[m] ?? 0),
            render: (r: Record<string, unknown>) =>
              formatMetric(toFraction(info(m).unit, r[m]), info(m).unit, 'table'),
          })),
        ]}
        share={{
          value: (r) => Number(r.visitors ?? 0),
          total: Math.max(1, Number(totals?.visitors ?? 0)),
        }}
        shareBase="visitors"
      />
    </Card>
  )
}

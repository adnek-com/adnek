import { AlertTriangle } from 'lucide-react'
import { type ChangeEvent, useId, useState } from 'react'
import {
  Aside,
  DangerButton,
  DangerZone,
  FactList,
  FormPage,
  Group,
  NoAccess,
  Row,
  Value,
} from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { errorText, holds, type MeOrg, useCurrentOrg } from '@/features/iam/api'
import { ConfirmDialog, RelTime, SwitchRow } from '@/features/iam/common'
import { useSites } from '@/lib/api/client'
import { formatCount, formatDay } from '@/lib/format'
import { t } from '@/lib/i18n'
import {
  type DataExport,
  useDataExport,
  useDeleteDataExport,
  useSaveDataExport,
} from './data-export-api'

interface Form {
  enabled: boolean
  endpoint: string
  bucket: string
  region: string
  prefix: string
  access_key_id: string
  secret_access_key: string
  visitor_ids: boolean
}

const toForm = (d: DataExport): Form => ({
  enabled: d.destination?.enabled ?? true,
  endpoint: d.destination?.endpoint ?? '',
  bucket: d.destination?.bucket ?? '',
  region: d.destination?.region ?? '',
  prefix: d.destination?.prefix ?? '',
  access_key_id: d.destination?.access_key_id ?? '',
  secret_access_key: '',
  visitor_ids: d.destination?.visitor_ids ?? false,
})

/**
 * Organization › Data export: the S3-compatible bucket the worker writes every website's and app's raw
 * events and visits to once a day, and the latest file per website or app.
 */
export function DataExportPane() {
  const org = useCurrentOrg()
  const canManage = !!org && holds(org.permissions, 'org:manage')
  const q = useDataExport(canManage ? org.id : undefined)
  const title = t('Data export')
  if (org && !canManage) {
    return (
      <FormPage title={title}>
        <NoAccess pane={title} reason={t('the admin or owner role')} />
      </FormPage>
    )
  }
  if (!org || !q.data) {
    return (
      <FormPage
        title={title}
        banner={
          q.isError && (
            <Banner tone="danger">
              {t('Couldn’t load the data export.')} {errorText(q.error)}
            </Banner>
          )
        }
      >
        {!q.isError && (
          <Group title={t('Destination')}>
            {[1, 2, 3].map((i) => (
              <Row key={i} label="">
                <Skeleton className="h-4 w-full" />
              </Row>
            ))}
          </Group>
        )}
      </FormPage>
    )
  }
  return <DataExportForm key={org.id} org={org} saved={q.data} />
}

function DataExportForm({ org, saved }: { org: MeOrg; saved: DataExport }) {
  const id = useId()
  const save = useSaveDataExport(org.id)
  const stored = toForm(saved)
  const [form, setForm] = useState(stored)
  const set = (p: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...p }))
  }
  const dest = saved.destination
  const dirty = (Object.keys(form) as (keyof Form)[]).some((k) => form[k] !== stored[k])
  const group = useDirtyGroup(t('Data export'), {
    dirty,
    invalid:
      !form.endpoint.trim() ||
      !form.bucket.trim() ||
      !form.access_key_id.trim() ||
      (!dest?.secret_set && !form.secret_access_key),
    saving: save.isPending,
    onDiscard: () => {
      save.reset()
      setForm(stored)
    },
    onSave: async () => {
      try {
        const d = await save.mutateAsync({
          ...form,
          endpoint: form.endpoint.trim(),
          bucket: form.bucket.trim(),
          region: form.region.trim() || undefined,
          prefix: form.prefix.trim() || undefined,
          access_key_id: form.access_key_id.trim(),
          secret_access_key: form.secret_access_key || undefined,
        })
        setForm(toForm(d))
        toast({ title: t('Changes saved'), tone: 'success' })
      } catch {
        // shown in the banner
      }
    },
  })
  const field = (k: 'endpoint' | 'bucket' | 'region' | 'prefix' | 'access_key_id') => ({
    id: `${id}-${k}`,
    spellCheck: false,
    autoComplete: 'off',
    'data-1p-ignore': true,
    'data-lpignore': 'true',
    value: form[k],
    onChange: (e: ChangeEvent<HTMLInputElement>) => set({ [k]: e.target.value }),
  })
  const trimmed = form.prefix.trim().replace(/^\/+|\/+$/g, '')
  const prefix = trimmed ? `${trimmed}/` : ''
  return (
    <FormPage
      title={t('Data export')}
      lede={t(
        'Once a day, adnek writes the raw events and visits of every website and app to your S3-compatible bucket, one file each per UTC day. Warehouses and BI tools load them from there.',
      )}
      banner={save.isError && <Banner tone="danger">{errorText(save.error)}</Banner>}
      aside={
        <Aside title={t('Status')}>
          <FactList
            facts={[
              {
                label: t('Export'),
                value: dest ? (dest.enabled ? t('On') : t('Paused')) : t('Not set up'),
              },
              { label: t('Format'), value: t('NDJSON, gzip') },
              { label: t('Schedule'), value: t('Daily, after 02:00 UTC') },
            ]}
          />
          <p className="text-callout text-fg-muted">
            {t(
              'Files are named {path}. A day is written again only if it failed; failed days are retried every hour for a week.',
              { path: `${prefix}site=<id>/date=YYYY-MM-DD/events.ndjson.gz` },
            )}
          </p>
        </Aside>
      }
    >
      <Group title={t('Destination')}>
        <Row
          label={t('Endpoint')}
          htmlFor={`${id}-endpoint`}
          description={t('e.g. https://s3.eu-central-1.amazonaws.com')}
        >
          <Input type="url" {...field('endpoint')} />
        </Row>
        <Row label={t('Bucket')} htmlFor={`${id}-bucket`}>
          <Input {...field('bucket')} />
        </Row>
        <Row
          label={t('Region')}
          htmlFor={`${id}-region`}
          description={t('Empty means us-east-1, which most S3-compatible services accept.')}
        >
          <Input {...field('region')} />
        </Row>
        <Row
          label={t('Prefix')}
          htmlFor={`${id}-prefix`}
          description={t('Optional folder in the bucket, e.g. adnek')}
        >
          <Input {...field('prefix')} />
        </Row>
        <Row label={t('Access key ID')} htmlFor={`${id}-access_key_id`}>
          <Input {...field('access_key_id')} />
        </Row>
        <Row
          label={t('Secret access key')}
          htmlFor={`${id}-secret`}
          description={
            dest?.secret_set
              ? t('Stored encrypted. Leave empty to keep it.')
              : t('Stored encrypted, never shown again.')
          }
        >
          <Input
            id={`${id}-secret`}
            type="password"
            autoComplete="new-password"
            data-1p-ignore
            data-lpignore="true"
            value={form.secret_access_key}
            onChange={(e) => set({ secret_access_key: e.target.value })}
          />
        </Row>
      </Group>
      <Group
        title={t('Contents')}
        footer={t(
          'Without visitor IDs, events and visits still share a visit ID, so they can be joined.',
        )}
      >
        <SwitchRow
          id={`${id}-enabled`}
          label={t('Daily export')}
          description={t('Off pauses the export; the settings stay.')}
          checked={form.enabled}
          onChange={(enabled) => set({ enabled })}
        />
        <SwitchRow
          id={`${id}-visitor-ids`}
          label={t('Include visitor IDs')}
          description={t(
            'Adds visitor and user IDs for websites and apps whose visitor log is on. Visitor-level data: check your legal basis.',
          )}
          checked={form.visitor_ids}
          onChange={(visitor_ids) => set({ visitor_ids })}
        />
        <GroupSaveActions group={group} />
      </Group>
      {dest && <SiteStatus org={org} saved={saved} />}
      {dest && <RemoveExport org={org} />}
    </FormPage>
  )
}

/** The latest file and attempt per website or app; groups are never exported. */
function SiteStatus({ org, saved }: { org: MeOrg; saved: DataExport }) {
  const list = (useSites().data ?? []).filter((s) => s.org_id === org.id && s.kind !== 'group')
  const byId = new Map(saved.sites.map((s) => [s.site_id, s] as const))
  if (list.length === 0) return null
  return (
    <Group title={t('Websites and apps')}>
      {list.map((site) => {
        const s = byId.get(site.id)
        const last = s?.last_day
          ? t('Last file {day} · Events: {events} · Visits: {visits}', {
              day: formatDay(s.last_day, 'medium'),
              events: formatCount(s.events),
              visits: formatCount(s.visits),
            })
          : t('No file yet')
        return (
          <Row
            key={site.id}
            label={site.name}
            description={s && !s.ok ? `${last} · ${s.error ?? ''}` : last}
          >
            {s && !s.ok ? (
              <span className="inline-flex items-center gap-1.5 text-callout text-danger">
                <AlertTriangle aria-hidden className="size-4" />
                {t('Failing')}
              </span>
            ) : (
              <Value>
                <RelTime iso={s?.last_run_at} never={t('Waiting')} />
              </Value>
            )}
          </Row>
        )
      })}
    </Group>
  )
}

function RemoveExport({ org }: { org: MeOrg }) {
  const [open, setOpen] = useState(false)
  const del = useDeleteDataExport(org.id)
  return (
    <DangerZone>
      <Row
        label={t('Remove data export')}
        description={t(
          'Stops the export and forgets the bucket and its key. Files already written stay.',
        )}
      >
        <DangerButton onClick={() => setOpen(true)}>{t('Remove data export…')}</DangerButton>
      </Row>
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title={t('Remove data export?')}
        description={t(
          'Stops the export and forgets the bucket and its key. Files already written stay.',
        )}
        confirm={t('Remove')}
        onConfirm={() => del.mutateAsync()}
      />
    </DangerZone>
  )
}

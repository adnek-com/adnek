import { useId, useState } from 'react'
import { FormPage, Group, NoAccess, Row, Value } from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { EmptyState } from '@/components/ui/empty-state'
import { CheckRow } from '@/components/ui/input'
import { RelTime } from '@/components/ui/rel-time'
import { Skeleton } from '@/components/ui/skeleton'
import { SwitchRow } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { errorText, holds, type MeOrg, useCurrentOrg, useMembers } from '@/features/iam/api'
import { usePaneAccess } from '@/features/settings/panes'
import { useUpdateSite } from '@/features/sites/sites-api'
import { type Site, useSites } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import {
  type CrossSite,
  type OrgDetail,
  PAUSING_PRESETS,
  turnsOn,
  useOrgDetail,
  useSaveCrossSite,
} from './cross-site-api'

const MECHANISMS: { key: keyof CrossSite; label: string; help: string }[] = [
  {
    key: 'cookieless',
    label: t('Cookieless visitors'),
    help: t('Same network and browser on the same day count as one visitor. An estimate.'),
  },
  {
    key: 'consented',
    label: t('Consented visitors'),
    help: t('Links between your websites carry the visitor id of people who consented.'),
  },
  {
    key: 'user_ids',
    label: t('User IDs'),
    help: t('The same user ID is one person wherever user IDs are kept.'),
  },
]

/**
 * Organization › Privacy: "Recognize visitors across websites and apps" (three mechanisms, owner
 * with step-up and the controller confirmation) and the per website or app Include switch.
 */
export function OrgPrivacyPane() {
  const org = useCurrentOrg()
  const detail = useOrgDetail(org?.id)
  const count = usePaneAccess()?.siteCount
  if (!org) return <NoAccess pane={t('Privacy')} reason={t('an organization')} />
  // Not listed below two websites or apps (panes.ts); a direct link gets one line.
  if (count !== undefined && count < 2)
    return (
      <FormPage title={t('Privacy')}>
        <EmptyState
          size="note"
          title={t(
            'Recognizing visitors across websites and apps needs two or more websites or apps.',
          )}
        />
      </FormPage>
    )
  return (
    <FormPage
      title={t('Privacy')}
      readOnly={!holds(org.permissions, 'security:manage')}
      banner={detail.isError && <Banner tone="danger">{errorText(detail.error)}</Banner>}
    >
      {detail.data ? (
        <CrossSiteForm key={org.id} org={org} detail={detail.data} />
      ) : (
        !detail.isError && (
          <Group title={t('Recognize visitors across websites and apps')}>
            {MECHANISMS.map((m) => (
              <Row key={m.key} label="">
                <Skeleton className="h-4 w-full" />
              </Row>
            ))}
          </Group>
        )
      )}
    </FormPage>
  )
}

function CrossSiteForm({ org, detail }: { org: MeOrg; detail: OrgDetail }) {
  const id = useId()
  const canEdit = holds(org.permissions, 'security:manage')
  const save = useSaveCrossSite(org.id)
  const stored = detail.cross_site_visitors
  const [form, setForm] = useState(stored)
  const [confirmed, setConfirmed] = useState(false)
  // Save without the confirmation: say why at the checkbox (it carries no aria-invalid to find).
  const [missing, setMissing] = useState(false)
  const needsConfirm = turnsOn(stored, form)
  const dirty = (Object.keys(form) as (keyof CrossSite)[]).some((k) => form[k] !== stored[k])
  const group = useDirtyGroup(t('Recognize visitors across websites and apps'), {
    dirty,
    saving: save.isPending,
    onDiscard: () => {
      save.reset()
      setForm(stored)
      setConfirmed(false)
      setMissing(false)
    },
    onSave: async () => {
      if (needsConfirm && !confirmed) {
        setMissing(true)
        document.getElementById(`${id}-controller`)?.focus()
        return
      }
      try {
        const o = await save.mutateAsync({
          cross_site_visitors: form,
          ...(needsConfirm ? { controller_confirmed: true } : {}),
        })
        setForm(o.cross_site_visitors)
        setConfirmed(false)
        toast({ title: t('Changes saved'), tone: 'success' })
      } catch {
        // shown in the banner
      }
    },
  })
  const sites = (useSites().data ?? []).filter((s) => s.org_id === org.id && s.kind !== 'group')
  const members = useMembers(holds(org.permissions, 'members:read') ? org.id : undefined).data
  const confirmer = members?.find((m) => m.user_id === detail.controller_confirmed_by)?.name
  const paused = new Map(detail.cross_site_paused.map((p) => [p.site_id, p.preset] as const))
  const pausedNames = sites.filter((s) => paused.has(s.id)).map((s) => s.name)
  const anyOn = Object.values(stored).some(Boolean)
  return (
    <>
      {save.isError && <Banner tone="danger">{errorText(save.error)}</Banner>}
      {anyOn && pausedNames.length > 0 && (
        <Banner tone="warning">
          {t(
            'Paused for {names}: the CNIL exemption and Strict EU don’t allow recognizing visitors across websites and apps.',
            { names: pausedNames.join(', ') },
          )}
        </Banner>
      )}
      <Group
        id="cross-site"
        title={t('Recognize visitors across websites and apps')}
        footer={t(
          'Groups and All websites and apps then count each person once. Data stored earlier keeps its own visitor ids.',
        )}
      >
        {MECHANISMS.map((m) =>
          canEdit ? (
            <SwitchRow
              key={m.key}
              id={`${id}-${m.key}`}
              label={m.label}
              description={m.help}
              checked={form[m.key]}
              onChange={(v) => {
                save.reset()
                setForm({ ...form, [m.key]: v })
              }}
            />
          ) : (
            <Row key={m.key} label={m.label} description={m.help}>
              <Value>{stored[m.key] ? t('On') : t('Off')}</Value>
            </Row>
          ),
        )}
        {canEdit && needsConfirm ? (
          <div className="border-t px-(--card-p) py-1">
            <CheckRow
              id={`${id}-controller`}
              label={t('All websites and apps of {name} belong to one data controller', {
                name: org.name,
              })}
              description={t('Needed to turn this on. Saved with your name in the audit log.')}
              checked={confirmed}
              onChange={setConfirmed}
            />
            {missing && !confirmed && (
              <p role="alert" className="pb-2 pl-7 text-callout text-danger">
                {t('Confirm this to turn it on.')}
              </p>
            )}
          </div>
        ) : (
          detail.controller_confirmed_at && (
            <Row
              label={t('One data controller')}
              description={confirmer ? t('Confirmed by {name}', { name: confirmer }) : undefined}
            >
              <Value>
                <RelTime iso={detail.controller_confirmed_at} />
              </Value>
            </Row>
          )
        )}
        <GroupSaveActions group={group} />
      </Group>
      {sites.length > 0 && (
        <Group
          id="include"
          title={t('Websites and apps')}
          footer={t('Turned off, a website or app keeps its own visitor ids.')}
        >
          {sites.map((s) => (
            <IncludeRow
              key={s.id}
              site={s}
              preset={paused.get(s.id)}
              canEdit={holds(org.permissions, 'sites:manage')}
            />
          ))}
        </Group>
      )}
    </>
  )
}

/** One website or app: Include on or off, saved at once; a pausing preset says so on its line. */
function IncludeRow({ site, preset, canEdit }: { site: Site; preset?: string; canEdit: boolean }) {
  const save = useUpdateSite(site.id)
  const checked = save.isPending ? Boolean(save.variables?.cross_site) : site.cross_site
  const description = preset
    ? t('Paused: {preset}', { preset: PAUSING_PRESETS[preset] ?? preset })
    : site.domain
  if (!canEdit)
    return (
      <Row label={site.name} description={description}>
        <Value>{site.cross_site ? t('Included') : t('Not included')}</Value>
      </Row>
    )
  return (
    <SwitchRow
      id={`include-${site.id}`}
      label={site.name}
      description={description}
      checked={checked}
      onChange={(v) =>
        save.mutate(
          { cross_site: v },
          {
            onSuccess: () =>
              toast({
                title: v
                  ? t('{name} included', { name: site.name })
                  : t('{name} not included', { name: site.name }),
                tone: 'success',
              }),
            onError: (e) =>
              toast({
                title: t('Couldn’t change {label}', { label: site.name }),
                description: e.message,
                tone: 'error',
              }),
          },
        )
      }
    />
  )
}

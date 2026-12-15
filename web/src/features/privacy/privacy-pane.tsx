import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { ListEditor } from '@/components/settings/list-editor'
import { Aside, FactList, FormPage, Group, Row, Value } from '@/components/settings/page'
import { Banner } from '@/components/ui/banner'
import { Button, buttonVariants } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { SwitchRow } from '@/features/iam/common'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import type { Site } from '@/lib/api/client'
import { ymd } from '@/lib/dates'
import { hasFeature } from '@/lib/features'
import { formatPercent, formatRelativeTime } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import {
  CONSENT_MODES,
  type ConsentMode,
  LOCATION_DETAIL,
  type LocationDetail,
  locationLabel,
  useConsentRate,
  usePresets,
} from './gdpr-api'
import { PresetDialog } from './preset-dialog'
import {
  inSentence,
  PRIVACY_LISTS,
  type Privacy,
  type PrivacyPatch,
  RETENTION,
  type RetentionMonths,
  retentionConsequence,
  usePrivacy,
  useSavePrivacy,
} from './privacy-api'
import { MAX_URL_RULES, URLRulesEditor } from './url-rules-editor'

type ListKey = keyof typeof PRIVACY_LISTS

/**
 * Site › Privacy (settings.md §7): read-first, no SaveBar. Retention and the switches commit per
 * control (an alert before shortening retention, Undo on the switches); lists are summary rows with
 * a list-editor dialog; the opt-out snippet lives in Tracking & snippets.
 */
export function PrivacyPane() {
  const site = useCurrentSite()
  const privacy = usePrivacy(site?.id)
  if (!site || !privacy.data) {
    return (
      <FormPage
        title={t('Privacy')}
        banner={
          privacy.isError && (
            <Banner
              tone="danger"
              action={<Button onClick={() => privacy.refetch()}>{t('Try again')}</Button>}
            >
              {t('Couldn’t load the privacy settings.')}
            </Banner>
          )
        }
      >
        {!site && <EmptyState size="page" title={t('No websites or apps yet')} />}
      </FormPage>
    )
  }
  return <PrivacyContent site={site} saved={privacy.data} />
}

const LIST_COPY = (site: Site): Record<ListKey, { title: string; description: string }> => ({
  hosts: {
    title: t('Edit allowed hosts'),
    description: t(
      'Pages on {domain} and its subdomains are always allowed. Add other hosts that send events for this website, e.g. a staging host or localhost; each includes its subdomains.',
      { domain: site.domain },
    ),
  },
  refs: {
    title: t('Edit referral exclusions'),
    description: t(
      'Visits arriving from these hosts count as direct, not as referrals, e.g. a payment provider or a sign-in page. Each includes its subdomains. {domain}, its sibling subdomains and the allowed hosts never count as referrers.',
      { domain: site.domain },
    ),
  },
  ips: {
    title: t('Edit excluded IP addresses'),
    description: t('Requests from these addresses or ranges are not counted, e.g. your office.'),
  },
  uas: {
    title: t('Edit excluded user agents'),
    description: t(
      'Requests whose user agent contains one of these texts are not counted (case-insensitive), e.g. UptimeRobot.',
    ),
  },
  params: {
    title: t('Edit removed URL parameters'),
    description: t(
      'Removed from page URLs and referrers before storage. Campaign parameters (utm_*, mtm_*) are kept.',
    ),
  },
})

function PrivacyContent({ site, saved }: { site: Site; saved: Privacy }) {
  const canManage = useMayManage('sites:manage')
  const save = useSavePrivacy(site.id)
  const [message, setMessage] = useState('')
  const [error, setError] = useState<string>()
  const [shorten, setShorten] = useState<RetentionMonths>()
  const [editing, setEditing] = useState<ListKey>()
  const [editingRules, setEditingRules] = useState(false)
  // While a commit is in flight the control shows its new value.
  const pending: PrivacyPatch | undefined = save.isPending ? save.variables : undefined
  const retention = pending?.retention_months ?? saved.retention_months
  const dnt = pending?.respect_dnt ?? saved.respect_dnt
  const noIp = pending?.store_ip_none ?? saved.store_ip_none
  const consent = pending?.consent_mode ?? saved.consent_mode
  const location = pending?.location_detail ?? saved.location_detail
  const withoutKey = pending?.accept_without_key ?? saved.accept_without_key
  const presets = usePresets()
  const [presetOpen, setPresetOpen] = useState(false)
  const preset = presets.data?.find((p) => p.id === saved.preset)

  function commit(patch: PrivacyPatch, done: string, undo?: PrivacyPatch) {
    setError(undefined)
    save.mutate(patch, {
      onSuccess: () => {
        setMessage(done)
        toast({
          title: done,
          tone: 'success',
          action: undo && { label: t('Undo'), onClick: () => commit(undo, t('Change undone')) },
        })
      },
      onError: (e) => {
        setError(e.message)
        setMessage(t('Couldn’t save: {message}', { message: e.message }))
      },
    })
  }

  function changeRetention(m: RetentionMonths) {
    if (m === saved.retention_months) return
    const shortening = m !== 0 && (saved.retention_months === 0 || m < saved.retention_months)
    if (shortening) setShorten(m)
    else
      commit(
        { retention_months: m },
        m === 0 ? t('Data is now kept forever') : t('Data is now kept for {m} months', { m }),
      )
  }

  const copy = LIST_COPY(site)
  const spec = editing && PRIVACY_LISTS[editing]
  const defaults = saved.default_excluded_query_params
  const listRow = (key: ListKey, empty: string, extra?: ReactNode) => (
    <ListRow
      key={key}
      label={PRIVACY_LISTS[key].label}
      // Servers before the allowed-hosts fix omit the field: treat a missing list as empty.
      values={saved[PRIVACY_LISTS[key].field] ?? []}
      max={PRIVACY_LISTS[key].max}
      empty={empty}
      extra={extra}
      onEdit={canManage ? () => setEditing(key) : undefined}
    />
  )

  return (
    <FormPage
      title={t('Privacy')}
      lede={t(
        'What adnek stores for {name} and for how long. Changes apply right away and only to new data, except retention.',
        { name: site.name },
      )}
      readOnly={!canManage}
      banner={error && <Banner tone="danger">{t('Couldn’t save: {error}', { error })}</Banner>}
      aside={
        <Stores
          site={site}
          saved={saved}
          retention={retention}
          noIp={noIp}
          dnt={dnt}
          consent={consent}
          location={location}
          presetName={preset?.name ?? t('Custom')}
        />
      }
    >
      <p aria-live="polite" className="sr-only">
        {message}
      </p>

      <Group
        title={t('Compliance preset')}
        footer={t('Not legal advice. See the compliance guide in the docs.')}
      >
        <Row
          label={preset?.name ?? (presets.data ? t('Custom') : t('Preset'))}
          description={preset?.summary ?? t('Your own combination of the settings below.')}
        >
          {canManage && presets.data && (
            <Button aria-haspopup="dialog" onClick={() => setPresetOpen(true)}>
              {tr('Change{span}…', {
                span: <span className="sr-only"> {t('compliance preset')}</span>,
              })}
            </Button>
          )}
        </Row>
      </Group>

      <Group title={t('Data retention')}>
        <Row
          label={t('Keep data for')}
          description={retentionConsequence(retention)}
          htmlFor={canManage ? 'privacy-retention' : undefined}
        >
          {canManage ? (
            <Select
              id="privacy-retention"
              value={String(retention)}
              onValueChange={(v) => changeRetention(Number(v) as RetentionMonths)}
              options={RETENTION.map((r) => ({
                value: String(r.value),
                label: r.value === 25 ? t('{value} (default)', { value: r.label }) : r.label,
              }))}
            />
          ) : (
            <Value>{RETENTION.find((r) => r.value === retention)?.label}</Value>
          )}
        </Row>
      </Group>

      <Group title={t('Consent')}>
        <Row
          label={t('Consent')}
          description={CONSENT_MODES.find((c) => c.value === consent)?.description}
          htmlFor={canManage ? 'privacy-consent' : undefined}
        >
          {canManage ? (
            <Select
              id="privacy-consent"
              value={consent}
              onValueChange={(v) => {
                const m = v as ConsentMode
                if (m !== saved.consent_mode)
                  commit(
                    { consent_mode: m },
                    t('Consent: {label}', {
                      label: CONSENT_MODES.find((c) => c.value === m)?.label,
                    }),
                    { consent_mode: saved.consent_mode },
                  )
              }}
              options={CONSENT_MODES.map((c) => ({ value: c.value, label: c.label }))}
            />
          ) : (
            <Value>{CONSENT_MODES.find((c) => c.value === consent)?.label}</Value>
          )}
        </Row>
        <ConsentFeatures
          site={site}
          saved={saved}
          pending={pending}
          canManage={canManage}
          commit={commit}
        />
      </Group>

      {hasFeature(site, 'recordings') && site.kind !== 'group' && (
        <RecordingSettings saved={saved} pending={pending} canManage={canManage} commit={commit} />
      )}

      <Group title={t('Visitor signals')}>
        {canManage ? (
          <>
            <SwitchRow
              id="privacy-dnt"
              label={t('Honor Do Not Track and Global Privacy Control')}
              description={t('Visits from browsers that send DNT or GPC are not counted.')}
              checked={dnt}
              onChange={(v) =>
                commit(
                  { respect_dnt: v },
                  v ? t('Do Not Track and GPC honored') : t('Do Not Track and GPC ignored'),
                  { respect_dnt: !v },
                )
              }
            />
            <SwitchRow
              id="privacy-no-ip"
              label={t('Don’t process IP addresses')}
              description={t('Country, region and city stay empty for new visits.')}
              checked={noIp}
              onChange={(v) =>
                commit(
                  { store_ip_none: v },
                  v
                    ? t('IP addresses are no longer processed')
                    : t('IP addresses are processed again'),
                  { store_ip_none: !v },
                )
              }
            />
            <Row
              label={t('Location detail')}
              description={
                noIp
                  ? t('No location is stored while IP addresses aren’t processed.')
                  : t('The finest location stored for new visits.')
              }
              htmlFor="privacy-location"
            >
              <Select
                id="privacy-location"
                value={location}
                disabled={noIp}
                onValueChange={(v) => {
                  const l = v as LocationDetail
                  if (l !== saved.location_detail)
                    commit(
                      { location_detail: l },
                      t('Location detail: {locationLabel}', { locationLabel: locationLabel(l) }),
                      {
                        location_detail: saved.location_detail,
                      },
                    )
                }}
                options={LOCATION_DETAIL.map((l) => ({ value: l.value, label: l.label }))}
              />
            </Row>
          </>
        ) : (
          <>
            <Row label={t('Honor Do Not Track and Global Privacy Control')}>
              <Value>{dnt ? t('On') : t('Off')}</Value>
            </Row>
            <Row label={t('Don’t process IP addresses')}>
              <Value>{noIp ? t('On') : t('Off')}</Value>
            </Row>
            <Row label={t('Location detail')}>
              <Value>{locationLabel(location)}</Value>
            </Row>
          </>
        )}
        <Row
          label={t('Opt-out checkbox for your privacy policy')}
          description={t(
            'Lets visitors stop being counted. The snippet lives with the tracking code.',
          )}
        >
          <Link
            to="/settings/$pane"
            params={{ pane: 'tracking' }}
            search={{ action: 'opt-out' }}
            className={buttonVariants({ variant: 'secondary' })}
          >
            {t('Get the snippet')}
          </Link>
        </Row>
      </Group>

      {/* Accepted hosts joins the exclusions (v3 §2.2); its row is absent until the server
          returns allowed_hosts (settings.md §7 Privacy, row 3). */}
      <Group
        title={t('Hosts and exclusions')}
        footer={t(
          'Events from other hosts and excluded requests are dropped before anything is stored.',
        )}
      >
        {canManage ? (
          <SwitchRow
            id="privacy-without-key"
            label={t('Accept events without a key')}
            description={tr('Off: events without a key are dropped. {link}', {
              link: (
                <Link
                  to="/settings/$pane"
                  params={{ pane: 'keys' }}
                  className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
                >
                  {t('Publishable keys')}
                </Link>
              ),
            })}
            checked={withoutKey}
            onChange={(v) =>
              commit(
                { accept_without_key: v },
                v ? t('Events without a key are accepted') : t('Events without a key are dropped'),
                { accept_without_key: !v },
              )
            }
          />
        ) : (
          <Row label={t('Accept events without a key')}>
            <Value>{withoutKey ? t('On') : t('Off')}</Value>
          </Row>
        )}
        {saved.allowed_hosts !== undefined &&
          listRow('hosts', t('Only {domain} and its subdomains.', { domain: site.domain }))}
        {saved.referral_exclusions !== undefined && listRow('refs', t('None.'))}
        {listRow('ips', t('None.'))}
        {listRow('uas', t('None. Bots and crawlers are always excluded.'))}
        {listRow(
          'params',
          t('None.'),
          defaults.length > 0 &&
            t('Plus {length} always-removed names like {slice}.', {
              length: defaults.length,
              slice: defaults.slice(0, 3).join(', '),
            }),
        )}
      </Group>

      {saved.url_rules !== undefined && site.kind !== 'group' && (
        <Group
          title={t('URL rewriting')}
          footer={t(
            'Rules apply to page URLs, referrers and link targets of new data, after the removed URL parameters.',
          )}
        >
          <ListRow
            label={t('URL rewrite rules')}
            values={saved.url_rules.map((r) => `${r.pattern} → ${r.replacement}`)}
            max={MAX_URL_RULES}
            empty={t('None. Pages with ids in their path are stored one by one.')}
            onEdit={canManage ? () => setEditingRules(true) : undefined}
          />
        </Group>
      )}

      {editingRules && (
        <URLRulesEditor
          rules={saved.url_rules ?? []}
          example={`https://${site.domain}/`}
          onClose={() => setEditingRules(false)}
          onSave={async (url_rules) => {
            await save.mutateAsync({ url_rules })
            const done = t('{label} saved', { label: t('URL rewrite rules') })
            setMessage(done)
            toast({
              title: done,
              description: t('Applies to new data within a minute.'),
              tone: 'success',
            })
          }}
        />
      )}

      {presetOpen && presets.data && (
        <PresetDialog
          saved={saved}
          presets={presets.data}
          onClose={() => setPresetOpen(false)}
          onApply={async (id) => {
            await save.mutateAsync({ preset: id })
            const done = t('{name} preset applied', {
              name: presets.data?.find((p) => p.id === id)?.name,
            })
            setMessage(done)
            toast({ title: done, tone: 'success' })
          }}
        />
      )}

      {editing && spec && (
        <ListEditor
          open
          onOpenChange={(o) => !o && setEditing(undefined)}
          title={copy[editing].title}
          description={copy[editing].description}
          entryLabel={spec.entry}
          placeholder={spec.placeholder}
          values={saved[spec.field] ?? []}
          max={spec.max}
          validate={spec.validate}
          onSave={async (values) => {
            await save.mutateAsync({ [spec.field]: values })
            const done = t('{label} saved', { label: spec.label })
            setMessage(done)
            toast({
              title: done,
              description: t('Applies to new data within a minute.'),
              tone: 'success',
            })
          }}
        />
      )}

      <Dialog open={shorten !== undefined} onOpenChange={(o) => !o && setShorten(undefined)}>
        {shorten !== undefined && (
          <DialogContent role="alertdialog" hideClose>
            <DialogHeader>
              <DialogTitle>
                {t('Delete data older than {shorten} months?', { shorten })}
              </DialogTitle>
              <DialogDescription>
                {t(
                  'Data of {name} older than {shorten} months is deleted within a day. This can’t be undone.',
                  { name: site.name, shorten },
                )}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button autoFocus onClick={() => setShorten(undefined)}>
                {t('Cancel')}
              </Button>
              <Button
                variant="danger"
                onClick={() => {
                  commit(
                    { retention_months: shorten },
                    t('Data is now kept for {shorten} months', { shorten }),
                  )
                  setShorten(undefined)
                }}
              >
                {t('Delete older data')}
              </Button>
            </DialogFooter>
          </DialogContent>
        )}
      </Dialog>
    </FormPage>
  )
}

/**
 * Aside "What adnek stores" (v3 §3): what the settings mean for the stored data, not their values
 * again; the last deletion run lives only here.
 */
function Stores({
  site,
  saved,
  retention,
  noIp,
  dnt,
  consent,
  location,
  presetName,
}: {
  site: Site
  saved: Privacy
  retention: number
  noIp: boolean
  dnt: boolean
  consent: ConsentMode
  location: LocationDetail
  presetName: string
}) {
  const ran = saved.retention_ran_at
  // Cookieless sites store every visit as anonymous, so the rate would always read 0.
  const rate = useConsentRate(
    site.id,
    site.timezone,
    ymd(new Date(), site.timezone),
    consent !== 'cookieless',
  )
  return (
    <Aside title={t('What adnek stores')}>
      <FactList
        facts={[
          {
            label: t('Events'),
            value: retention
              ? t('Deleted after {retention} months', { retention })
              : t('Kept forever'),
          },
          ...(retention
            ? [
                {
                  label: t('Last deletion run'),
                  value: ran
                    ? formatRelativeTime(Math.max(0, (Date.now() - Date.parse(ran)) / 1000))
                    : t('Within a day'),
                },
              ]
            : []),
          { label: t('Preset'), value: presetName },
          {
            label: t('IP addresses'),
            value: noIp ? t('Not processed') : t('Anonymized before storage'),
          },
          { label: t('Location'), value: noIp ? t('None') : locationLabel(location) },
          { label: t('DNT/GPC visits'), value: dnt ? t('Not counted') : t('Counted') },
          {
            label: t('Device storage'),
            value: consent === 'cookieless' ? t('None') : t('After consent only'),
          },
          ...(consent !== 'cookieless' && rate !== undefined
            ? [
                {
                  label: t('Consented visits'),
                  value: t('{rate} (30 days)', { rate: formatPercent(rate) }),
                },
              ]
            : []),
        ]}
      />
      <p className="text-callout text-fg-muted">
        {t('Retention applies to all stored data; the other settings only to new data.')}
      </p>
    </Aside>
  )
}

/** Summary row of a list: label, the first 3 entries as mono chips + "+n", the counter, Edit…/Add…. */
function ListRow({
  label,
  values,
  max,
  empty,
  extra,
  onEdit,
}: {
  label: string
  values: string[]
  max: number
  empty: string
  extra?: ReactNode
  onEdit?: () => void
}) {
  const verb = values.length ? t('Edit') : t('Add')
  return (
    <div className="flex min-h-(--set-row) flex-wrap items-center gap-x-4 gap-y-2 border-t px-(--card-p) py-2 first:border-t-0">
      <div className="flex min-w-0 flex-1 basis-48 flex-col gap-1">
        <span className="text-body font-medium text-fg">{label}</span>
        {values.length > 0 ? (
          <span className="flex min-w-0 flex-wrap items-center gap-1.5">
            {values.slice(0, 3).map((v) => (
              <code
                key={v}
                className="max-w-full truncate rounded-sm bg-subtle px-1.5 py-0.5 font-mono text-caption text-fg"
              >
                {v}
              </code>
            ))}
            {values.length > 3 && (
              <span className="text-callout text-fg-muted">+{values.length - 3}</span>
            )}
          </span>
        ) : (
          <span className="text-callout text-fg-muted">{empty}</span>
        )}
        {extra && <span className="text-callout text-fg-muted">{extra}</span>}
      </div>
      <span className="ml-auto flex shrink-0 items-center gap-4">
        <span className="text-callout text-fg-muted tabular-nums">
          {t('{length} of {max}', { length: values.length, max })}
        </span>
        {onEdit && (
          <Button aria-haspopup="dialog" onClick={onEdit}>
            {verb}
            <span className="sr-only"> {inSentence(label)}</span>…
          </Button>
        )}
      </span>
    </div>
  )
}

/**
 * The consent-bound tracking extensions: both act only on visits with consent, so
 * they are off (and say why) while the site counts cookieless only.
 */
function ConsentFeatures({
  site,
  saved,
  pending,
  canManage,
  commit,
}: {
  site: Site
  saved: Privacy
  pending: PrivacyPatch | undefined
  canManage: boolean
  commit: (patch: PrivacyPatch, done: string, undo?: PrivacyPatch) => void
}) {
  const xd = pending?.cross_domain_linking ?? saved.cross_domain_linking
  const uid = pending?.user_id_enabled ?? saved.user_id_enabled
  const cookieless = (pending?.consent_mode ?? saved.consent_mode) === 'cookieless'
  const hosts = [site.domain, ...(saved.allowed_hosts ?? [])]
  const why = cookieless ? t(' Needs consent, so it has no effect while consent is ignored.') : ''
  const xdText =
    hosts.length > 1
      ? t(
          'Links between {hosts} carry the visitor’s consented id for 2 minutes, so the visit continues.{why}',
          { hosts: hosts.join(', '), why },
        )
      : t(
          'Add the other domains to Allowed hosts first. Cookieless visits continue across them anyway.{why}',
          { why },
        )
  const uidText = t(
    '{command} links visits of signed-in visitors. Stored only as a keyed hash, never the raw id.{why}',
    { command: "adnek('setUserId')", why },
  )
  if (!canManage)
    return (
      <>
        <Row label={t('Link visits across domains')} description={xdText}>
          <Value>{xd ? t('On') : t('Off')}</Value>
        </Row>
        <Row label={t('Keep user IDs')} description={uidText}>
          <Value>{uid ? t('On') : t('Off')}</Value>
        </Row>
      </>
    )
  return (
    <>
      <SwitchRow
        id="privacy-cross-domain"
        label={t('Link visits across domains')}
        description={xdText}
        checked={xd}
        onChange={(v) =>
          commit(
            { cross_domain_linking: v },
            v ? t('Cross-domain linking on') : t('Cross-domain linking off'),
            { cross_domain_linking: !v },
          )
        }
      />
      <SwitchRow
        id="privacy-user-id"
        label={t('Keep user IDs')}
        description={uidText}
        checked={uid}
        onChange={(v) =>
          commit({ user_id_enabled: v }, v ? t('User IDs are kept') : t('User IDs are dropped'), {
            user_id_enabled: !v,
          })
        }
      />
    </>
  )
}

const SAMPLE_RATES = [1, 5, 10, 25, 50, 100]

/**
 * Session recordings (feature recordings): how many consented visits are recorded and whether page
 * text shows. Inputs are always masked; in consent mode cookieless nothing is recorded.
 */
function RecordingSettings({
  saved,
  pending,
  canManage,
  commit,
}: {
  saved: Privacy
  pending: PrivacyPatch | undefined
  canManage: boolean
  commit: (patch: PrivacyPatch, done: string, undo?: PrivacyPatch) => void
}) {
  const rate = pending?.recording_sample_rate ?? saved.recording_sample_rate
  const text = pending?.recording_unmask_text ?? saved.recording_unmask_text
  const cookieless = (pending?.consent_mode ?? saved.consent_mode) === 'cookieless'
  const label = (n: number) => formatPercent(n / 100)
  const rateText = cookieless
    ? t('Nothing is recorded while consent is ignored: recordings need consent.')
    : t('Share of visitors who consent that are recorded. Update the snippet after a change.')
  const textText = t(
    'Off: every text is replaced by asterisks. Input values are always masked; mark elements with data-adnek-mask to keep them masked or data-adnek-block to leave them out.',
  )
  return (
    <Group title={t('Session recordings')}>
      <Row
        label={t('Record')}
        description={rateText}
        htmlFor={canManage ? 'privacy-rec-rate' : undefined}
      >
        {canManage ? (
          <Select
            id="privacy-rec-rate"
            value={String(rate)}
            onValueChange={(v) =>
              commit(
                { recording_sample_rate: Number(v) },
                t('Recording {rate} of consented visits', { rate: label(Number(v)) }),
                { recording_sample_rate: saved.recording_sample_rate },
              )
            }
            options={SAMPLE_RATES.map((n) => ({
              value: String(n),
              label: n === 10 ? t('{value} (default)', { value: label(n) }) : label(n),
            }))}
          />
        ) : (
          <Value>{label(rate)}</Value>
        )}
      </Row>
      {canManage ? (
        <SwitchRow
          id="privacy-rec-text"
          label={t('Show page text')}
          description={textText}
          checked={text}
          onChange={(v) =>
            commit(
              { recording_unmask_text: v },
              v ? t('Recordings show page text') : t('Recordings mask page text'),
              { recording_unmask_text: !v },
            )
          }
        />
      ) : (
        <Row label={t('Show page text')} description={textText}>
          <Value>{text ? t('On') : t('Off')}</Value>
        </Row>
      )}
    </Group>
  )
}

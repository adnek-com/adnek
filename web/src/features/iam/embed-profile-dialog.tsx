import { type ComponentProps, type FormEvent, useId, useState } from 'react'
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
import { CheckRow, Field, Input } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { useSites } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { type EmbedProfile, errorText, type MeOrg } from './api'
import { useCreateEmbedProfile, useUpdateEmbedProfile } from './mutations'
import { ReauthGate } from './reauth-dialog'

// Embed profiles (MCP concept §6.6): what the short-lived embed tokens an app's backend mints may read. Every query
// of a token is filtered on a trusted dimension (a srv_ custom property only an ingest token can send) equal to the
// token's subject, so each user of the app sees only their own data.

/** The MCP tools an embed token may call, in plain language. */
export const EMBED_TOOLS = [
  { tool: 'query', label: t('Reports') },
  { tool: 'get_timeseries', label: t('Time series') },
  { tool: 'get_anomalies', label: t('Unusual days') },
  { tool: 'render_chart', label: t('Chart images') },
] as const

type Scope = 'props' | 'visit_props'
const KEY_RE = /^[A-Za-z0-9_.-]{1,60}$/
const DIM_RE = /^(props|visit_props)\.srv_(.*)$/

/** An input shown after the fixed srv_ prefix; Field's id and aria props reach the input. */
function SrvKeyInput({ className, ...props }: ComponentProps<'input'>) {
  return (
    <div className="flex min-w-0">
      <code className="flex items-center rounded-l-md border border-r-0 border-border-input bg-subtle px-2.5 font-mono text-body text-fg-muted">
        srv_
      </code>
      <Input {...props} className="rounded-l-none font-mono" />
    </div>
  )
}

/** Create (no profile) or edit an embed profile; both need a fresh sign-in. */
export function EmbedProfileDialog({
  org,
  profile,
  onClose,
}: {
  org: MeOrg
  profile?: EmbedProfile
  onClose: (saved: boolean) => void
}) {
  const id = useId()
  const sites = useSites()
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === org.id && s.kind !== 'group')
  const dim = profile?.filter_dimension.match(DIM_RE)
  const [name, setName] = useState(profile?.name ?? '')
  const [siteIds, setSiteIds] = useState<number[]>(profile?.site_ids ?? [])
  const [scope, setScope] = useState<Scope>((dim?.[1] as Scope) ?? 'props')
  const [key, setKey] = useState(dim?.[2] ?? '')
  const [tools, setTools] = useState<string[]>(profile?.tools ?? EMBED_TOOLS.map((x) => x.tool))
  const [commerce, setCommerce] = useState(profile?.classes.includes('commerce') ?? false)
  const [ttl, setTtl] = useState(String(profile?.ttl_minutes ?? 15))
  const [quota, setQuota] = useState(String(profile?.quota_per_min ?? 20))
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  // Saved, but the property has (or may have: the check failed) data from before adnek trusted srv_ properties: say
  // so before closing.
  const [legacy, setLegacy] = useState<'found' | 'unknown'>()

  const inRange = (v: string, max: number) => /^\d+$/.test(v) && Number(v) >= 1 && Number(v) <= max
  const errors = {
    name: !name.trim() ? t('Name the profile, e.g. “Customer portal”.') : undefined,
    sites: siteIds.length === 0 ? t('Choose at least one website or app.') : undefined,
    key: !key
      ? t('Enter the property key.')
      : !KEY_RE.test(key)
        ? t('Use only letters, digits, “_”, “.” and “-”.')
        : undefined,
    tools: tools.length === 0 ? t('Choose at least one tool.') : undefined,
    ttl: !inRange(ttl, 60)
      ? t('Enter a whole number from {min} to {max}.', { min: 1, max: 60 })
      : undefined,
    quota: !inRange(quota, 600)
      ? t('Enter a whole number from {min} to {max}.', { min: 1, max: 600 })
      : undefined,
  }
  const shown: Partial<typeof errors> = tried ? errors : {}
  const toggle = <T,>(list: T[], v: T, on: boolean) =>
    on ? [...list, v] : list.filter((x) => x !== v)

  const createEmbedProfile = useCreateEmbedProfile()
  const updateEmbedProfile = useUpdateEmbedProfile({ wait: false })
  async function save(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (Object.values(errors).some(Boolean)) return
    const body = {
      name: name.trim(),
      site_ids: siteIds,
      filter_dimension: `${scope}.srv_${key}`,
      tools,
      classes: commerce ? ['aggregate', 'commerce'] : ['aggregate'],
      ttl_minutes: Number(ttl),
      quota_per_min: Number(quota),
    }
    setBusy(true)
    setError(undefined)
    try {
      const saved = await (profile
        ? updateEmbedProfile(org.id, profile.id, body)
        : createEmbedProfile(org.id, body))
      if (saved.legacy_data) setLegacy(saved.legacy_data)
      else onClose(true)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  if (legacy)
    return (
      <Dialog open onOpenChange={(o) => !o && onClose(true)}>
        <DialogContent size="md">
          <DialogHeader>
            <DialogTitle>{t('Profile saved')}</DialogTitle>
            <DialogDescription>{name.trim()}</DialogDescription>
          </DialogHeader>
          <Banner tone="warning">
            {legacy === 'unknown'
              ? t(
                  'adnek couldn’t check whether events of these websites and apps carry srv_{key} from before adnek accepted srv_ properties only from your backend. If you sent that key before, visitors may have set those older values, so a user could see data that isn’t theirs. Use a new key, or make sure that data came from your backend.',
                  { key },
                )
              : t(
                  'Some events of these websites and apps carry srv_{key} from before adnek accepted srv_ properties only from your backend. Visitors may have set those older values, so a user could see data that isn’t theirs. Use a new key, or make sure that data came from your backend.',
                  { key },
                )}
          </Banner>
          <DialogFooter>
            <Button variant="primary" onClick={() => onClose(true)}>
              {t('Done')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    )

  return (
    <Dialog open onOpenChange={(o) => !o && onClose(false)}>
      <DialogContent size="md">
        <ReauthGate>
          <form onSubmit={save} noValidate className="flex flex-col gap-5">
            <DialogHeader>
              <DialogTitle>
                {profile ? t('Edit {name}', { name: profile.name }) : t('New embed profile')}
              </DialogTitle>
              <DialogDescription>
                {t(
                  'Your app’s backend mints a short-lived token per user with this profile. Each token reads only the data of its user.',
                )}
              </DialogDescription>
            </DialogHeader>
            {error && <Banner tone="danger">{error}</Banner>}
            <Field
              label={t('Name')}
              error={shown.name}
              helper={t('Shown in AI access and the audit log.')}
            >
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                maxLength={100}
                autoComplete="off"
                autoFocus
              />
            </Field>
            <fieldset aria-describedby={shown.sites ? `${id}-sites-err` : undefined}>
              <legend className="text-headline text-fg">{t('Websites and apps')}</legend>
              {orgSites.map((s) => (
                <CheckRow
                  key={s.id}
                  id={`${id}-site-${s.id}`}
                  label={s.name}
                  description={s.domain}
                  checked={siteIds.includes(s.id)}
                  onChange={(on) => setSiteIds((l) => toggle(l, s.id, on))}
                />
              ))}
              {shown.sites && (
                <p id={`${id}-sites-err`} role="alert" className="text-callout text-danger">
                  {shown.sites}
                </p>
              )}
            </fieldset>
            <fieldset className="flex flex-col gap-3">
              <legend className="mb-2 text-headline text-fg">{t('Filter dimension')}</legend>
              <SegmentedControl
                label={t('Filter dimension')}
                value={scope}
                onValueChange={setScope}
                options={[
                  { value: 'props', label: t('Per event') },
                  { value: 'visit_props', label: t('Per visit') },
                ]}
              />
              <Field
                label={t('Property key')}
                error={shown.key}
                helper={t(
                  'A custom property whose key starts with srv_. adnek accepts it only from your backend with an ingest token, so visitors can’t fake it. Per visit uses the visit’s first value.',
                )}
              >
                <SrvKeyInput
                  value={key}
                  onChange={(e) => setKey(e.target.value)}
                  maxLength={60}
                  autoComplete="off"
                  spellCheck={false}
                />
              </Field>
            </fieldset>
            <fieldset aria-describedby={shown.tools ? `${id}-tools-err` : undefined}>
              <legend className="text-headline text-fg">{t('Tools')}</legend>
              {EMBED_TOOLS.map((x) => (
                <CheckRow
                  key={x.tool}
                  id={`${id}-tool-${x.tool}`}
                  label={x.label}
                  description={<code className="font-mono">{x.tool}</code>}
                  checked={tools.includes(x.tool)}
                  onChange={(on) => setTools((l) => toggle(l, x.tool, on))}
                />
              ))}
              {shown.tools && (
                <p id={`${id}-tools-err`} role="alert" className="text-callout text-danger">
                  {shown.tools}
                </p>
              )}
            </fieldset>
            <CheckRow
              id={`${id}-commerce`}
              label={t('Commerce data')}
              description={t('Orders, revenue and subscriptions.')}
              checked={commerce}
              onChange={setCommerce}
            />
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label={t('Token lifetime in minutes')} error={shown.ttl}>
                <Input
                  type="number"
                  min={1}
                  max={60}
                  inputMode="numeric"
                  value={ttl}
                  onChange={(e) => setTtl(e.target.value)}
                />
              </Field>
              <Field label={t('Calls per minute per user')} error={shown.quota}>
                <Input
                  type="number"
                  min={1}
                  max={600}
                  inputMode="numeric"
                  value={quota}
                  onChange={(e) => setQuota(e.target.value)}
                />
              </Field>
            </div>
            <DialogFooter>
              <Button onClick={() => onClose(false)}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {profile ? t('Save') : t('Create profile')}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

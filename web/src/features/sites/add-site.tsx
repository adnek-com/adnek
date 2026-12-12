import { Link, useNavigate } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { Page } from '@/components/layout/page'
import { Toolbar } from '@/components/layout/toolbar'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { Combobox } from '@/components/ui/combobox'
import { Field, Input } from '@/components/ui/input'
import { Stepper } from '@/components/ui/stepper'
import { toast } from '@/components/ui/toast'
import { useCurrentOrg } from '@/features/iam/api'
import { ApiError, useSites } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import { setLastSite } from '@/lib/last-site'
import type { ProfileId } from '@/lib/modules'
import { usePageTitle } from '@/lib/page-title'
import { ProfilePicker, RelatedSiteHint } from './site-profile'
import {
  browserTimeZone,
  currencyOptions,
  defaultCurrency,
  normalizeDomain,
  type SiteForm,
  siteErrors,
  timeZoneOptions,
  useCreateSite,
} from './sites-api'

/**
 * §5.10 step "Add site": name, domain, time zone (browser zone) and currency (from the region).
 * On success the new site's Overview shows the install + "waiting for the first event" step.
 */
export function AddSite() {
  usePageTitle(t('Add site'))
  const navigate = useNavigate()
  const sites = useSites()
  const first = sites.data?.length === 0
  const create = useCreateSite()
  const org = useCurrentOrg() // users in several organizations add the site to the current one
  const [form, setForm] = useState<SiteForm>(() => ({
    name: '',
    domain: '',
    timezone: browserTimeZone(),
    currency: defaultCurrency(),
  }))
  // UX-11: time zone and currency default to the ones most used by the org's sites (a German agency gets
  // Europe/Berlin and EUR, not the browser region's USD); the browser's only without sites. A field
  // the user changed keeps its value.
  const touched = useRef(new Set<string>())
  useEffect(() => {
    const own = (sites.data ?? []).filter((s) => !s.rollup && (!org || s.org_id === org.id))
    const most = (values: string[]) => {
      const n = new Map<string, number>()
      for (const v of values) if (v) n.set(v, (n.get(v) ?? 0) + 1)
      return [...n.entries()].sort((a, b) => b[1] - a[1])[0]?.[0]
    }
    const timezone = most(own.map((s) => s.timezone))
    const currency = most(own.map((s) => s.currency))
    setForm((f) => ({
      ...f,
      ...(timezone && !touched.current.has('timezone') && { timezone }),
      ...(currency && !touched.current.has('currency') && { currency }),
    }))
  }, [sites.data, org])
  // The org's default site type (Settings › Organization › General) is preselected.
  const [picked, setProfile] = useState<ProfileId>()
  const profile = picked ?? org?.default_site_profile ?? 'website'
  // Errors show after the first submit attempt, then update as the user types.
  const [tried, setTried] = useState(false)
  const errors = siteErrors(form)
  const shown = tried ? errors : {}
  const conflict = create.error instanceof ApiError && create.error.status === 409
  const server = create.error instanceof ApiError && !conflict ? create.error.message : undefined
  const fields = useRef<HTMLFormElement>(null)
  const set = (patch: Partial<SiteForm>) => {
    create.reset()
    for (const k of Object.keys(patch)) touched.current.add(k)
    setForm((f) => ({ ...f, ...patch }))
  }
  const host = normalizeDomain(form.domain)

  function submit(e: React.FormEvent) {
    e.preventDefault()
    setTried(true)
    if (Object.keys(errors).length > 0) {
      // Focus the first invalid field (its error is announced via role="alert").
      requestAnimationFrame(() =>
        fields.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus(),
      )
      return
    }
    create.mutate(
      {
        org_id: org?.id,
        name: form.name.trim(),
        domain: form.domain.trim(),
        timezone: form.timezone,
        currency: form.currency,
        profile,
      },
      {
        onSuccess: (s) => {
          setLastSite(s.id)
          toast({
            title: t('{name} added', { name: s.name }),
            description: t('Install the snippet to start counting.'),
            tone: 'success',
          })
          navigate({ to: '/sites/$siteId', params: { siteId: String(s.id) } })
        },
      },
    )
  }

  return (
    <Page width="wide">
      <Toolbar
        crumbs={
          first
            ? [{ label: t('Add your first site') }]
            : [{ label: t('All sites'), link: { to: '/sites' } }, { label: t('Add site') }]
        }
      />
      {/* v3 §2.2 T2: the form column (stepper + form), then the aside; the aside folds after the
          form below a 64rem container. */}
      <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-(--set-gap) @min-[64rem]/page:grid-cols-[minmax(0,1fr)_var(--set-aside)]">
        <div className="flex min-w-0 flex-col gap-4">
          <Stepper steps={[t('Add site'), t('Install snippet'), t('First pageview')]} current={0} />
          <Card>
            <CardContent className="flex flex-col gap-5 pt-5">
              {first && (
                <p className="text-body text-fg-muted">
                  {t(
                    'adnek counts visits without cookies. Add the website you want to measure; the next step gives you the snippet for its pages.',
                  )}
                </p>
              )}
              {server && <Banner tone="danger">{server}</Banner>}
              <form ref={fields} noValidate onSubmit={submit} className="flex flex-col gap-4">
                <Field
                  label={t('Domain')}
                  helper={
                    host && host !== form.domain.trim()
                      ? t('Saved as {host}', { host })
                      : t('Where the site runs, e.g. shop.example.com. Pasting a URL works too.')
                  }
                  error={
                    conflict
                      ? t('{host} already has a site in this organization.', {
                          host: host ?? t('This domain'),
                        })
                      : shown.domain
                  }
                >
                  <Input
                    value={form.domain}
                    onChange={(e) => set({ domain: e.target.value })}
                    onBlur={() => {
                      // Suggest the typed host (Unicode, not punycode) as the name.
                      if (!form.name.trim() && host) set({ name: displayHost(form.domain) })
                    }}
                    inputMode="url"
                    autoComplete="off"
                    autoCapitalize="off"
                    spellCheck={false}
                    placeholder={t('e.g. shop.example.com')}
                    autoFocus
                  />
                </Field>
                {!first && host && !shown.domain && <RelatedSiteHint host={host} orgId={org?.id} />}
                <Field
                  label={t('Name')}
                  helper={t('Shown in the site switcher and reports.')}
                  error={shown.name}
                >
                  <Input
                    value={form.name}
                    onChange={(e) => set({ name: e.target.value })}
                    maxLength={100}
                    autoComplete="off"
                  />
                </Field>
                <Field
                  label={t('Time zone')}
                  helper={t('Days in reports start at midnight in this zone.')}
                  error={shown.timezone}
                >
                  <Combobox
                    label={t('Time zone')}
                    value={form.timezone}
                    onValueChange={(timezone) => set({ timezone })}
                    options={timeZoneOptions()}
                    searchPlaceholder={t('Find a time zone…')}
                    emptyText={t('No time zone matches')}
                  />
                </Field>
                <Field
                  label={t('Currency')}
                  helper={t('For revenue values of goals and events.')}
                  error={shown.currency}
                >
                  <Combobox
                    label={t('Currency')}
                    value={form.currency}
                    onValueChange={(currency) => set({ currency })}
                    options={currencyOptions()}
                    searchPlaceholder={t('Find a currency…')}
                    emptyText={t('No currency matches')}
                  />
                </Field>
                <ProfilePicker value={profile} onChange={setProfile} />
                <div className="mt-2 flex flex-wrap justify-end gap-3">
                  {!first && (
                    <Button asChild variant="secondary">
                      <Link to="/sites" activeOptions={{ exact: true }}>
                        {t('Cancel')}
                      </Link>
                    </Button>
                  )}
                  <Button type="submit" variant="primary" loading={create.isPending}>
                    {t('Add site')}
                  </Button>
                </div>
              </form>
            </CardContent>
          </Card>
        </div>
        <aside
          aria-labelledby="add-site-next"
          className="flex flex-col gap-2 text-callout text-fg-muted"
        >
          <h2 id="add-site-next" className="text-headline text-fg">
            {t('What happens next')}
          </h2>
          <p>
            {tr(
              "You get a one-line snippet for the site's pages. Add it once, before the closing {tag}.",
              {
                tag: <code className="font-mono text-fg">&lt;/head&gt;</code>,
              },
            )}
          </p>
          <p>
            {t("The site's Overview waits for the first pageview and confirms it within seconds.")}
          </p>
          <p>
            {t(
              'You can change the name, time zone and currency later in Settings › General, and the features in Settings › Features.',
            )}
          </p>
        </aside>
      </div>
    </Page>
  )
}

/** "https://www.Bücher.de/x" → "bücher.de": the host as typed, for a suggested name. */
const displayHost = (input: string) =>
  (
    input
      .trim()
      .replace(/^[a-z][a-z0-9+.-]*:\/\//i, '')
      .split(/[/:?#]/)[0] ?? ''
  )
    .replace(/^www\./i, '')
    .toLowerCase()

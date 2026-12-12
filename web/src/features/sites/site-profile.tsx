import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { toast } from '@/components/ui/toast'
import { api, unwrap } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { setLastSite } from '@/lib/last-site'
import { PROFILES, type ProfileId } from '@/lib/modules'

/**
 * "What kind of site is it?": seeds the feature modules and which
 * navigation groups start open. One radio list, one line per profile; everything stays editable in
 * Settings › Features.
 */
export function ProfilePicker({
  value,
  onChange,
}: {
  value: ProfileId
  onChange: (p: ProfileId) => void
}) {
  const id = useId()
  return (
    <fieldset className="flex flex-col gap-1.5" aria-describedby={`${id}-help`}>
      <legend className="mb-1.5 text-headline text-fg">{t('Kind of site')}</legend>
      <div className="flex flex-col rounded-md border">
        {PROFILES.map((p) => (
          <label
            key={p.id}
            className="flex min-h-11 cursor-pointer items-baseline gap-3 border-t px-3 py-2 first:border-t-0 has-checked:bg-subtle"
          >
            <input
              type="radio"
              name={id}
              value={p.id}
              checked={value === p.id}
              onChange={() => onChange(p.id)}
              className="relative top-0.5 size-4 shrink-0 accent-(--primary)"
            />
            <span className="flex min-w-0 flex-col">
              <span className="text-body text-fg">{p.label}</span>
              <span className="text-callout text-fg-muted">{p.description}</span>
            </span>
          </label>
        ))}
      </div>
      <p id={`${id}-help`} className="text-callout text-fg-muted">
        {t(
          'Sets the features and which report groups start open. Change both later in Settings › Features.',
        )}
      </p>
    </fieldset>
  )
}

/**
 * Level 2 of the site network: when the new domain is a subdomain of,
 * or shares the registrable domain with, a site you can read, ask whether it is the same user
 * journey. Same journey → add the domain as a host of that site (journeys, funnels and transitions
 * then work across hosts); separate → continue, combine later with a roll-up. Never merges by itself.
 */
export function RelatedSiteHint({ host, orgId }: { host?: string; orgId?: number }) {
  const navigate = useNavigate()
  const [dismissed, setDismissed] = useState<string>()
  const [busy, setBusy] = useState(false)
  const check = useQuery({
    queryKey: ['site-domain-check', orgId, host],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/site-domain-check', {
          params: { query: { domain: host as string, ...(orgId ? { org_id: orgId } : {}) } },
        }),
      ),
    enabled: Boolean(host?.includes('.')),
    staleTime: 60_000,
    retry: false,
  })
  const r = check.data
  if (!host || !r?.site || r.relation === 'none' || r.relation === 'same' || dismissed === host)
    return null
  const site = r.site
  const joinExisting = async () => {
    if (r.covered) {
      // Subdomains of the site's domain already count for it: only its snippet is needed there.
      setLastSite(site.id)
      void navigate({ to: '/settings/$pane', params: { pane: 'tracking' } })
      return
    }
    setBusy(true)
    try {
      const p = await unwrap(
        api.GET('/api/v1/sites/{id}/privacy', { params: { path: { id: site.id } } }),
      )
      await unwrap(
        api.PATCH('/api/v1/sites/{id}/privacy', {
          params: { path: { id: site.id } },
          body: { allowed_hosts: [...(p.allowed_hosts ?? []), host] },
        }),
      )
      toast({
        title: t('{host} added to {name}', { host, name: site.name }),
        description: t("Add {name}'s snippet to the pages on {host}.", { name: site.name, host }),
        tone: 'success',
      })
      setLastSite(site.id)
      void navigate({ to: '/settings/$pane', params: { pane: 'tracking' } })
    } catch (e) {
      toast({ title: t('Couldn’t add the host'), description: (e as Error).message, tone: 'error' })
    } finally {
      setBusy(false)
    }
  }
  return (
    <Banner tone="info">
      <p className="font-medium">
        {t('Same user journey as {name} ({domain})?', { name: site.name, domain: site.domain })}
      </p>
      <p className="text-fg-muted">
        {r.covered
          ? t(
              '{name} already counts {host}: add its snippet there, and journeys, funnels and transitions work across both.',
              { name: site.name, host },
            )
          : t(
              'Add {host} as a host of {name}: journeys, funnels and transitions then work across both.',
              { host, name: site.name },
            )}{' '}
        {t(
          'A separate site gets its own permissions and reports; combine them later with a roll-up.',
        )}
      </p>
      <div className="mt-2 flex flex-wrap gap-2">
        <Button size="sm" variant="secondary" loading={busy} onClick={joinExisting}>
          {r.covered ? `Use ${site.name}` : t('Add to {name}', { name: site.name })}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => setDismissed(host)}>
          {t('Create a separate site')}
        </Button>
      </div>
    </Banner>
  )
}

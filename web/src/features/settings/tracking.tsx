import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { Aside, Fact, FormPage, factText, Group, Row, Value } from '@/components/settings/page'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { OPT_OUT_SNIPPET, usePrivacy } from '@/features/privacy/privacy-api'
import { useSiteGroups } from '@/features/sites/groups-api'
import { useMayManage } from '@/features/sites/site-general-pane'
import { SiteSearch } from '@/features/tracking/site-search'
import { siteSnippetAttrs } from '@/features/tracking/tracking-api'
import { type Site, useSiteDetail, useSites } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import { hasModule, isAppSite } from '@/lib/modules'
import { useNow } from '@/lib/realtime'
import { AppSetup } from '../app/app-setup'
import { trackingFact } from './overview'
import { useCurrentSite } from './panes'
import { TrackingDomain, trackingOrigin } from './tracking-domain'

/** The tracking snippet of a site (also copied from ⌘K). */
export const trackingSnippet = (
  siteId: number,
  origin = window.location.origin,
  requireConsent = false,
  /** Tracking extension attributes (snippetAttrs). */
  attrs = '',
) =>
  `<script defer src="${origin}/adnek.js" data-site="${siteId}"${requireConsent ? ' data-require-consent="true"' : ''}${attrs}></script>`

/** The snippet-relevant modules that are on, for the Tracking pane ("Web Vitals, heartbeat"). */
function snippetFeatures(site: Site): string {
  const on = [
    hasModule(site, 'performance') && t('Web Vitals'),
    hasModule(site, 'content') && t('Content'),
    hasModule(site, 'behavior') && t('Heartbeat'),
  ].filter(Boolean)
  return on.length ? on.join(', ') : t('None')
}

/** What a consent banner calls (docs/privacy-and-compliance.md); cookieless sites need none. */
export const CONSENT_SNIPPET =
  "adnek('setConsent', true)  // the visitor accepted statistics\nadnek('setConsent', false) // declined or withdrew"

export interface InstallGuide {
  id: string
  label: string
  description: string
  /** One or two sentences above the code. */
  intro: string
  code: string
}

/** settings.md §7: one guide per platform; the snippets follow docs/tracking/README.md. */
export function installGuides(
  siteId: number,
  origin = window.location.origin,
  requireConsent = false,
  attrs = '',
): InstallGuide[] {
  const snippet = trackingSnippet(siteId, origin, requireConsent, attrs)
  return [
    {
      id: 'html',
      label: 'HTML',
      description: t('Static and server-rendered sites'),
      intro: t(
        'Paste the snippet into the shared {head} template of your pages. Nothing else is needed.',
        { head: '<head>' },
      ),
      code: snippet,
    },
    {
      id: 'react',
      label: t('React'),
      description: t('Vite, Create React App, Next.js'),
      intro: t(
        'React with Vite or Create React App: put the snippet into index.html. Next.js: load it once in the root layout. Route changes are tracked automatically; don’t send pageviews yourself.',
      ),
      code: `// app/layout.tsx
import Script from 'next/script'

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>
        {children}
        <Script src="${origin}/adnek.js" data-site="${siteId}"${requireConsent ? ' data-require-consent="true"' : ''}${attrs} strategy="afterInteractive" />
      </body>
    </html>
  )
}`,
    },
    {
      id: 'wordpress',
      label: t('WordPress'),
      description: t('Theme or header plugin'),
      intro: t(
        'Add this to the functions.php of your child theme, or paste the snippet into a header-code plugin.',
      ),
      code: `add_action('wp_head', function () {
  echo '${snippet}';
});`,
    },
    {
      id: 'gtm',
      label: 'GTM',
      description: t('Custom HTML tag'),
      intro: t(
        'Create a tag of type Custom HTML with this code, set its trigger to All Pages, then submit and publish the container.',
      ),
      code: snippet,
    },
    {
      id: 'matomo',
      label: 'Matomo',
      description: t('Keep an existing matomo.js'),
      intro: t(
        'Point your Matomo tracker at adnek. The site ID is the adnek site ID ({siteId}); keep loading matomo.js from your Matomo or your own server.',
        { siteId },
      ),
      code: `var _paq = window._paq = window._paq || [];
_paq.push(['setTrackerUrl', '${origin}/matomo.php']);
_paq.push(['setSiteId', '${siteId}']);
_paq.push(['trackPageView']);
_paq.push(['enableLinkTracking']);`,
    },
  ]
}

/**
 * Site › Tracking & snippets (settings.md §7, T2; v3 §2.2): the site comes from the switcher (no
 * pane-level site select, B28). One install group: a platform segmented control above one code
 * block, then the visitor opt-out row. Then the tracking domain, and the aside "Status".
 * `?action=opt-out` opens the opt-out snippet.
 */
export function TrackingPane() {
  const sites = useSites()
  const site = useCurrentSite()
  const canManage = useMayManage('sites:manage')
  const search = useSearch({ strict: false }) as { action?: string }
  const navigate = useNavigate()
  const [optOut, setOptOut] = useState(search.action === 'opt-out')
  const [platform, setPlatform] = useState('html')
  const privacy = usePrivacy(site?.id).data
  const groups = useSiteGroups(site?.org_id).data
  const consent = privacy?.consent_mode
  useEffect(() => {
    if (search.action)
      navigate({ to: '/settings/$pane', params: { pane: 'tracking' }, search: {}, replace: true })
  }, [search.action, navigate])
  if (!site) {
    return (
      <FormPage title={t('Tracking & snippets')}>
        {!sites.isPending && <EmptyState size="page" title={t('No sites yet')} />}
      </FormPage>
    )
  }
  // App sites install the SDK; the web rows (consent calls, snippet features, opt-out, site search
  // parameters, tracking domain) don't apply to them.
  if (isAppSite(site)) {
    return (
      <FormPage
        title={t('Tracking & snippets')}
        lede={t('How to install adnek in {name} and check that events arrive.', {
          name: site.name,
        })}
        aside={<Status site={site} />}
      >
        <Group
          title={t('Install')}
          footer={t('Cookieless by default. IP addresses are anonymized before storage.')}
        >
          <Row label={t('Add to the app')} stacked>
            <AppSetup site={site} />
          </Row>
        </Group>
      </FormPage>
    )
  }
  const origin = trackingOrigin(site)
  // Cross-domain linking (Privacy) names the site's hosts in the snippet.
  // A site group sharing consented ids adds every member's hosts.
  const group = groups?.find(
    (g) =>
      g.sharing.consented &&
      g.site_ids.includes(site.id) &&
      !g.conflicts.some((c) => c.site_id === site.id),
  )
  const crossDomain = [
    ...new Set([
      ...(privacy?.cross_domain_linking ? [site.domain, ...(privacy.allowed_hosts ?? [])] : []),
      ...(group?.hosts ?? []),
    ]),
  ]
  const guides = installGuides(
    site.id,
    origin,
    consent === 'required',
    // Cookieless sites (CNIL preset): the tracker never stores an id, whatever the page calls (docs/privacy-and-compliance.md).
    siteSnippetAttrs(site, crossDomain) +
      (consent === 'cookieless' ? ' data-cookieless="true"' : ''),
  )
  const guide = guides.find((g) => g.id === platform) ?? guides[0]
  return (
    <FormPage
      title={t('Tracking & snippets')}
      lede={t('How to install adnek on {name} and check that events arrive.', { name: site.name })}
      aside={<Status site={site} />}
    >
      <Group
        title={t('Install')}
        footer={t('Cookieless by default. IP addresses are anonymized before storage.')}
      >
        <Row label={t('Add to every page on {domain}', { domain: site.domain })} stacked>
          <SegmentedControl
            label={t('Platform')}
            value={guide?.id ?? 'html'}
            onValueChange={setPlatform}
            options={guides.map((g) => ({ value: g.id, label: g.label }))}
            className="max-w-full flex-wrap self-start"
          />
          {guide && (
            <>
              <p className="text-callout text-fg-muted">{guide.intro}</p>
              <CodeBlock code={guide.code} label={t('Copy code')} />
            </>
          )}
        </Row>
        {consent && consent !== 'cookieless' && (
          <Row label={t('Consent banner')} stacked>
            <p className="text-callout text-fg-muted">
              {consent === 'required'
                ? t(
                    'Consent is required: nothing is counted until your banner calls this. The snippet above already waits for it.',
                  )
                : t(
                    'Optional: visitors are counted without cookies. When your banner gets consent, call this to recognise returning visitors.',
                  )}
            </p>
            <CodeBlock code={CONSENT_SNIPPET} label={t('Copy consent calls')} />
          </Row>
        )}
        {/* the snippet follows the site's feature modules. */}
        <Row
          label={t('Features in the snippet')}
          description={tr(
            "Web Vitals (Performance), content tracking and the engagement heartbeat (Behavior) follow the site's {link}.",
            {
              link: (
                <Link
                  to="/settings/$pane"
                  params={{ pane: 'features' }}
                  className="underline underline-offset-2"
                >
                  {t('features')}
                </Link>
              ),
            },
          )}
        >
          <Value>{snippetFeatures(site)}</Value>
        </Row>
        {crossDomain.length > 0 && (
          <Row
            label={t('Cross-domain linking')}
            description={
              group
                ? t('Links between {crossDomain} continue consented visits (site group {name}).', {
                    crossDomain: crossDomain.join(', '),
                    name: group.name,
                  })
                : t('Links between {crossDomain} continue consented visits. Set in Privacy.', {
                    crossDomain: crossDomain.join(', '),
                  })
            }
          >
            <Value>{t('On')}</Value>
          </Row>
        )}
        <Row
          label={t('Opt-out checkbox for your privacy policy')}
          description={t(
            'Lets visitors stop being counted. The choice stays in their browser (no cookie).',
          )}
        >
          <Button aria-haspopup="dialog" onClick={() => setOptOut(true)}>
            {t('Show snippet')}
          </Button>
        </Row>
      </Group>

      <SiteSearch site={site} canManage={canManage} />

      <TrackingDomain site={site} canManage={canManage} />

      <Dialog open={optOut} onOpenChange={setOptOut}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>{t('Opt-out for your privacy policy')}</DialogTitle>
            <DialogDescription>
              {t(
                'Paste this into your privacy policy page: a checkbox that lets visitors stop being counted in this browser and shows their current choice. Works on pages that load adnek.js.',
              )}
            </DialogDescription>
          </DialogHeader>
          <CodeBlock code={OPT_OUT_SNIPPET} label={t('Copy opt-out snippet')} />
        </DialogContent>
      </Dialog>
    </FormPage>
  )
}

/** Aside "Status": receiving / waiting (polls every 5 s) / stale, and where events are accepted from. */
function Status({ site }: { site: Site }) {
  const detail = useSiteDetail(site.id, true).data ?? site
  const now = useNow(30_000)
  const fact = trackingFact(detail.last_event_at, now)
  const privacy = usePrivacy(site.id).data
  const hosts = privacy?.allowed_hosts ?? []
  const app = isAppSite(site)
  return (
    <Aside
      title={t('Status')}
      status={
        privacy && (
          <p className="flex flex-col gap-0.5 text-fg-muted">
            <span>
              {app
                ? t('Accepted from the app IDs {ids}.', { ids: [site.domain, ...hosts].join(', ') })
                : t('Accepted from {domain} and its subdomains', { domain: site.domain })}
              {!app && hosts.length > 0 && t(', plus {hosts}', { hosts: hosts.join(', ') })}
              {!app && '.'}
            </span>
            <Link
              to="/settings/$pane"
              params={{ pane: 'privacy' }}
              className="w-fit text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('Edit in Privacy')}
            </Link>
          </p>
        )
      }
    >
      <p className="text-callout text-fg-muted">
        <Fact parts={fact} />
      </p>
      {/* Announces state changes only, not the ticking time. */}
      <span aria-live="polite" className="sr-only">
        {factText(fact.slice(0, 1))}
      </span>
      {!detail.last_event_at && (
        <p className="text-callout text-fg-muted">
          {app
            ? t('Checks every 5 seconds. Start the app with the SDK to send the first event.')
            : t(
                'Checks every 5 seconds. Open a page of {domain} with the snippet to send the first event.',
                { domain: site.domain },
              )}
        </p>
      )}
    </Aside>
  )
}

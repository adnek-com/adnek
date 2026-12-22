import { Link } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import type { ComponentType } from 'react'
import { Suspense, useEffect } from 'react'
import { Page } from '@/components/layout/page'
import { Toolbar } from '@/components/layout/toolbar'
import { PaneScope, PaneSection } from '@/components/settings/page'
import { SaveBar } from '@/components/settings/save-bar'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { useCan } from '@/features/iam/api'
import { t } from '@/lib/i18n'
import { lazyNamed } from '@/lib/lazy-named'
import { usePageTitle } from '@/lib/page-title'
import { IAM_PANES } from '../iam/panes'
import { NOTIFY_PANES } from '../notify/panes'
import { SettingsOverviewPage } from './overview'
import {
  needsSite,
  paneById,
  rememberPane,
  SECTION_LABELS,
  sectionPanes,
  useCurrentSite,
  usePaneAccess,
} from './panes'

/**
 * Pane id → component (settings.md §10). Each pane renders its own template and head row, and is
 * its own chunk: opening one doesn't download the others.
 */
const PANES: Record<string, ComponentType> = {
  ...IAM_PANES,
  ...NOTIFY_PANES,
  overview: SettingsOverviewPage,
  general: lazyNamed(() => import('../sites/site-general-pane'), 'GeneralPane'),
  features: lazyNamed(() => import('../sites/features-pane'), 'FeaturesPane'),
  tracking: lazyNamed(() => import('./tracking'), 'TrackingPane'),
  keys: lazyNamed(() => import('../tracking/keys-pane'), 'KeysPane'),
  store: lazyNamed(() => import('../tracking/store-pane'), 'StorePane'),
  setup: lazyNamed(() => import('./setup-checklist'), 'SetupChecklistPane'),
  goals: lazyNamed(() => import('../goals/goals-pane'), 'GoalsPane'),
  dimensions: lazyNamed(() => import('../tracking/dimensions-pane'), 'DimensionsPane'),
  privacy: lazyNamed(() => import('../privacy/privacy-pane'), 'PrivacyPane'),
  gdpr: lazyNamed(() => import('../privacy/gdpr-pane'), 'GdprPane'),
  'org-privacy': lazyNamed(() => import('../privacy/org-privacy-pane'), 'OrgPrivacyPane'),
  'custom-channels': lazyNamed(
    () => import('../channels/custom-channels-pane'),
    'CustomChannelsPane',
  ),
  'data-export': lazyNamed(() => import('../data-export/data-export-pane'), 'DataExportPane'),
  preferences: lazyNamed(() => import('./preferences'), 'PreferencesPane'),
  about: lazyNamed(() => import('./about'), 'AboutPane'),
}

/** /settings and /settings/<pane>: the pane, plus the SaveBar (bar slot, Ctrl/⌘ S, leave guard). */
export function SettingsPage({ pane }: { pane: string }) {
  const def = paneById(pane)
  usePageTitle(
    def && def.id !== 'overview' ? t('{label} · Settings', { label: def.label }) : t('Settings'),
  )
  useEffect(() => {
    if (def) rememberPane(def.id)
  }, [def])
  const Pane = def && PANES[def.id]
  // UX-09: a pane of a section renders the section's name as h1 and its panes as tabs.
  const site = useCurrentSite()
  const access = usePaneAccess()
  const section = def?.section && {
    title: SECTION_LABELS[def.section],
    tabs: sectionPanes(def.section, site, access).map((p) => ({
      id: p.id,
      label: p.tab ?? p.label,
      current: p.id === def.id,
    })),
  }
  // Site context or the pane's chunk still loading: keep the page title in place.
  const loading = def && (
    <Page width="wide">
      <Toolbar title={section ? section.title : def.label} />
    </Page>
  )
  return (
    <>
      <SaveBar />
      {/* With no website or app, every site pane shows the one state below (no per-pane variants). */}
      {def && needsSite(def) && access?.siteCount === 0 ? (
        <NoSites />
      ) : Pane && def.group === 'site' && !site ? (
        loading
      ) : Pane ? (
        <PaneScope.Provider value={def.group === 'site' ? site?.name : undefined}>
          <PaneSection.Provider value={section || undefined}>
            <Suspense fallback={loading}>
              <Pane />
            </Suspense>
          </PaneSection.Provider>
        </PaneScope.Provider>
      ) : (
        <Page width="wide">
          <Toolbar title={t('Settings')} />
          <EmptyState size="page" title={t('Unknown settings pane')} />
        </Page>
      )}
    </>
  )
}

/** Every pane that needs a website or app, while there is none: one state, one next step (Add website, Add app). */
function NoSites() {
  const canCreate = useCan('sites:create')
  return (
    <Page width="wide">
      <Toolbar title={t('Settings')} />
      <EmptyState
        size="page"
        title={t('No websites or apps yet')}
        action={
          canCreate && (
            <div className="flex flex-wrap gap-2">
              <Button variant="primary" asChild>
                <Link to="/sites/new">
                  <Plus aria-hidden="true" />
                  {t('Add website')}
                </Link>
              </Button>
              <Button asChild>
                <Link to="/sites/new" search={{ kind: 'app' }}>
                  <Plus aria-hidden="true" />
                  {t('Add app')}
                </Link>
              </Button>
            </div>
          )
        }
      />
    </Page>
  )
}

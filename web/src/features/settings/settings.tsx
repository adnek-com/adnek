import { Link } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import type { ComponentType } from 'react'
import { useEffect } from 'react'
import { Page } from '@/components/layout/page'
import { Toolbar } from '@/components/layout/toolbar'
import { PaneScope, PaneSection } from '@/components/settings/page'
import { SaveBar } from '@/components/settings/save-bar'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { useCan } from '@/features/iam/api'
import { t } from '@/lib/i18n'
import { usePageTitle } from '@/lib/page-title'
import { CustomChannelsPane } from '../channels/custom-channels-pane'
import { DataExportPane } from '../data-export/data-export-pane'
import { GoalsPane } from '../goals/goals-pane'
import { IAM_PANES } from '../iam/panes'
import { NOTIFY_PANES } from '../notify/panes'
import { GdprPane } from '../privacy/gdpr-pane'
import { OrgPrivacyPane } from '../privacy/org-privacy-pane'
import { PrivacyPane } from '../privacy/privacy-pane'
import { FeaturesPane } from '../sites/features-pane'
import { GeneralPane } from '../sites/site-general-pane'
import { DimensionsPane } from '../tracking/dimensions-pane'
import { KeysPane } from '../tracking/keys-pane'
import { StorePane } from '../tracking/store-pane'
import { AboutPane } from './about'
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
import { PreferencesPane } from './preferences'
import { SetupChecklistPane } from './setup-checklist'
import { TrackingPane } from './tracking'

/** Pane id → component (settings.md §10). Each pane renders its own template and head row. */
const PANES: Record<string, ComponentType> = {
  ...IAM_PANES,
  ...NOTIFY_PANES,
  overview: SettingsOverviewPage,
  general: GeneralPane,
  features: FeaturesPane,
  tracking: TrackingPane,
  keys: KeysPane,
  store: StorePane,
  setup: SetupChecklistPane,
  goals: GoalsPane,
  dimensions: DimensionsPane,
  privacy: PrivacyPane,
  gdpr: GdprPane,
  'org-privacy': OrgPrivacyPane,
  'custom-channels': CustomChannelsPane,
  'data-export': DataExportPane,
  preferences: PreferencesPane,
  about: AboutPane,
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
  return (
    <>
      <SaveBar />
      {/* With no website or app, every site pane shows the one state below (no per-pane variants). */}
      {def && needsSite(def) && access?.siteCount === 0 ? (
        <NoSites />
      ) : Pane && def.group === 'site' && !site ? (
        // Site context still loading: the pane would render nothing; keep the page title in place.
        <Page width="wide">
          <Toolbar title={section ? section.title : def.label} />
        </Page>
      ) : Pane ? (
        <PaneScope.Provider value={def.group === 'site' ? site?.name : undefined}>
          <PaneSection.Provider value={section || undefined}>
            <Pane />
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

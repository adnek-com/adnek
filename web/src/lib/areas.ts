import {
  ArrowUpRight,
  FileText,
  Globe,
  LayoutTemplate,
  type LucideIcon,
  Monitor,
  MousePointerClick,
  Search,
  Tags,
  UserCheck,
} from 'lucide-react'
import { t } from '@/lib/i18n'
import type { MetricUnit } from './format'

/** One report area (design-system §5.2): a sidebar item with ≤ 7 dimension tabs. */
export interface Area {
  id: string
  label: string
  icon: LucideIcon
  /** Dimension tabs, first = default; `metrics` overrides the area's table metrics for that tab, `dimension` the
   * dimension it queries (default: the tab id). */
  tabs: { id: string; label: string; metrics?: string[]; dimension?: string }[]
  /** Table metrics; the first one sorts and drives the share bar. */
  metrics: string[]
  /** KPI strip metrics. */
  kpis: string[]
  /** ⌘K search terms (Matomo / GA names). */
  aliases: string[]
  /** Ledger figure (navigation.md §6.1). */
  headline: Headline
  /** Listed only with this permission in the current org (visitor-level reports; the API decides). */
  perm?: string
}

export type Headline =
  | { kind: 'count'; metric: string }
  | { kind: 'top'; metric: 'visitors'; dimension: string }
  | { kind: 'none' }

/** The Overview row's figure (not an area). */
export const OVERVIEW_HEADLINE: Headline = { kind: 'count', metric: 'visitors' }

export interface MetricDef {
  id: string
  label: string
  unit: MetricUnit
}

/** Labels until every surface reads the catalog (names match /api/v1/catalog). */
export const METRICS: Record<string, MetricDef> = {
  visitors: { id: 'visitors', label: t('Visitors'), unit: 'count' },
  visits: { id: 'visits', label: t('Visits'), unit: 'count' },
  pageviews: { id: 'pageviews', label: t('Pageviews'), unit: 'count' },
  views_per_visit: { id: 'views_per_visit', label: t('Views per visit'), unit: 'ratio' },
  events: { id: 'events', label: t('Events'), unit: 'count' },
  downloads: { id: 'downloads', label: t('Downloads'), unit: 'count' },
  outlinks: { id: 'outlinks', label: t('Outlinks'), unit: 'count' },
  bounce_rate: { id: 'bounce_rate', label: t('Bounce rate'), unit: 'percent' },
  avg_visit_duration: {
    id: 'avg_visit_duration',
    label: t('Avg. visit duration'),
    unit: 'seconds',
  },
  exits: { id: 'exits', label: t('Exits'), unit: 'count' },
  exit_rate: { id: 'exit_rate', label: t('Exit rate'), unit: 'percent' },
  conversions: { id: 'conversions', label: t('Conversions'), unit: 'count' },
  conversion_rate: { id: 'conversion_rate', label: t('Conversion rate'), unit: 'percent' },
  // Ecommerce; amounts in the site currency.
  revenue: { id: 'revenue', label: t('Revenue'), unit: 'currency' },
  orders: { id: 'orders', label: t('Orders'), unit: 'count' },
  average_order_value: {
    id: 'average_order_value',
    label: t('Avg. order value'),
    unit: 'currency',
  },
  ecommerce_conversion_rate: {
    id: 'ecommerce_conversion_rate',
    label: t('Ecommerce conversion rate'),
    unit: 'percent',
  },
  abandoned_carts: { id: 'abandoned_carts', label: t('Abandoned carts'), unit: 'count' },
  revenue_per_visit: { id: 'revenue_per_visit', label: t('Revenue per visit'), unit: 'currency' },
  cart_visits: { id: 'cart_visits', label: t('Visits with cart'), unit: 'count' },
  order_visits: { id: 'order_visits', label: t('Visits with order'), unit: 'count' },
  products_sold: { id: 'products_sold', label: t('Products sold'), unit: 'count' },
  product_views: { id: 'product_views', label: t('Product views'), unit: 'count' },
  // Tracking extensions.
  searches: { id: 'searches', label: t('Searches'), unit: 'count' },
  search_visits: { id: 'search_visits', label: t('Visits with search'), unit: 'count' },
  searches_per_visit: { id: 'searches_per_visit', label: t('Searches per visit'), unit: 'ratio' },
  no_result_searches: { id: 'no_result_searches', label: t('Without results'), unit: 'count' },
  avg_time_on_page: { id: 'avg_time_on_page', label: t('Avg. time on page'), unit: 'seconds' },
  avg_scroll_depth: { id: 'avg_scroll_depth', label: t('Avg. scroll depth'), unit: 'percent' },
  content_impressions: { id: 'content_impressions', label: t('Impressions'), unit: 'count' },
  content_interactions: { id: 'content_interactions', label: t('Interactions'), unit: 'count' },
  content_interaction_rate: {
    id: 'content_interaction_rate',
    label: t('Interaction rate'),
    unit: 'percent',
  },
  vitals_samples: { id: 'vitals_samples', label: t('Page loads measured'), unit: 'count' },
  lcp_p75: { id: 'lcp_p75', label: 'LCP', unit: 'milliseconds' },
  inp_p75: { id: 'inp_p75', label: 'INP', unit: 'milliseconds' },
  cls_p75: { id: 'cls_p75', label: 'CLS', unit: 'ratio' },
  fcp_p75: { id: 'fcp_p75', label: 'FCP', unit: 'milliseconds' },
  ttfb_p75: { id: 'ttfb_p75', label: 'TTFB', unit: 'milliseconds' },
  users: { id: 'users', label: t('Users'), unit: 'count' },
  user_visits: { id: 'user_visits', label: t('Visits with user ID'), unit: 'count' },
  // Mobile apps (mobile-apps.md §5).
  installs: { id: 'installs', label: t('Installs'), unit: 'count' },
  updates: { id: 'updates', label: t('Updates'), unit: 'count' },
  exceptions: { id: 'exceptions', label: t('Exceptions'), unit: 'count' },
  crashes: { id: 'crashes', label: t('Crashes'), unit: 'count' },
  exception_visitors: { id: 'exception_visitors', label: t('Visitors with errors'), unit: 'count' },
  crash_free_visits: { id: 'crash_free_visits', label: t('Crash-free visits'), unit: 'percent' },
  crash_free_visitors: {
    id: 'crash_free_visitors',
    label: t('Crash-free visitors'),
    unit: 'percent',
  },
}

export const OVERVIEW_KPIS = [
  'visitors',
  'visits',
  'pageviews',
  'views_per_visit',
  'bounce_rate',
  'avg_visit_duration',
]

// Only dimensions the API serves today (D3: unbuilt tabs are absent).
export const AREAS: Area[] = [
  {
    id: 'pages',
    label: t('Pages'),
    icon: FileText,
    tabs: [
      // Avg. time on page: engaged time per pageview; not on the Overview cards. Avg. scroll depth: only with the
      // Behavior feature (AreaReport).
      {
        id: 'page',
        label: t('Paths'),
        metrics: ['visitors', 'pageviews', 'avg_time_on_page', 'avg_scroll_depth'],
      },
      { id: 'entry_page', label: t('Entry pages') },
      // Pages with exits: exits, visits that viewed the page, exit rate. The tab id
      // stays exit_page (URLs); rows are pages, so row gestures act on the page.
      {
        id: 'exit_page',
        label: t('Exit pages'),
        dimension: 'page',
        metrics: ['exits', 'visits', 'exit_rate'],
      },
      {
        id: 'title',
        label: t('Titles'),
        metrics: ['visitors', 'pageviews', 'avg_time_on_page', 'avg_scroll_depth'],
      },
      // Content groups: the page-scoped prop group (adnek('set', {group}, {scope: 'page'}), docs/tracking).
      { id: 'props.group', label: t('Content groups') },
      { id: 'host', label: t('Hosts') },
      // 404 tracking (adnek('notfound') / data-404): pick "404 Not found", then Paths lists the not-found pages.
      { id: 'page_status', label: t('Status codes') },
    ],
    metrics: ['visitors', 'pageviews'],
    kpis: OVERVIEW_KPIS,
    aliases: ['Behavior', 'Behaviour', 'Page URLs', 'Page titles', 'Time on page', 'Scroll depth'],
    headline: { kind: 'count', metric: 'pageviews' },
  },
  {
    id: 'sources',
    label: t('Sources'),
    icon: ArrowUpRight,
    tabs: [
      { id: 'channel', label: t('Channels') },
      { id: 'referrer_host', label: t('Referrers') },
      { id: 'utm_campaign', label: t('Campaigns') },
      { id: 'utm_source', label: t('UTM sources') },
      { id: 'utm_medium', label: t('UTM mediums') },
      { id: 'custom_channel', label: t('Custom channels') },
    ],
    metrics: ['visitors', 'visits'],
    kpis: OVERVIEW_KPIS,
    aliases: ['Acquisition', 'Referrers', 'Channels', 'Campaigns', 'All channels', 'Websites'],
    headline: { kind: 'top', metric: 'visitors', dimension: 'channel' },
  },
  {
    id: 'locations',
    label: t('Locations'),
    icon: Globe,
    tabs: [
      { id: 'country', label: t('Countries') },
      { id: 'region', label: t('Regions') },
      { id: 'city', label: t('Cities') },
    ],
    metrics: ['visitors', 'visits'],
    kpis: OVERVIEW_KPIS,
    aliases: ['Audience', 'Geo', 'Countries', 'Locations'],
    headline: { kind: 'top', metric: 'visitors', dimension: 'country' },
  },
  {
    id: 'devices',
    label: t('Devices'),
    icon: Monitor,
    tabs: [
      { id: 'device_type', label: t('Device types') },
      { id: 'browser', label: t('Browsers') },
      { id: 'os', label: t('Operating systems') },
      { id: 'os_version', label: t('OS versions') },
      { id: 'device_model', label: t('Device models') },
      { id: 'screen', label: t('Screen sizes') },
      { id: 'language', label: t('Languages') },
    ],
    metrics: ['visitors', 'visits'],
    kpis: OVERVIEW_KPIS,
    aliases: ['Audience', 'Software', 'Browsers', 'Operating systems', 'Resolution'],
    headline: { kind: 'top', metric: 'visitors', dimension: 'device_type' },
  },
  {
    id: 'events',
    label: t('Events'),
    icon: MousePointerClick,
    tabs: [{ id: 'event_name', label: t('Event names') }],
    metrics: ['events', 'visitors'],
    kpis: ['events', 'downloads', 'outlinks'],
    aliases: ['Custom events', 'Downloads', 'Outlinks'],
    headline: { kind: 'count', metric: 'events' },
  },
  // Tracking extensions; no ledger figure (the figure query stays at 4).
  {
    id: 'search',
    label: t('Internal search'),
    icon: Search,
    tabs: [
      { id: 'search_keyword', label: t('Keywords') },
      { id: 'search_no_result', label: t('No results') },
      { id: 'search_category', label: t('Categories') },
    ],
    metrics: ['searches', 'search_visits'],
    kpis: ['searches', 'search_visits', 'searches_per_visit', 'no_result_searches'],
    aliases: ['Search keywords', 'Internal search', 'No result keywords', 'Search categories'],
    headline: { kind: 'none' },
  },
  {
    id: 'content',
    label: t('Content'),
    icon: LayoutTemplate,
    tabs: [
      { id: 'content_name', label: t('Names') },
      { id: 'content_piece', label: t('Pieces') },
      { id: 'content_target', label: t('Targets') },
    ],
    metrics: ['content_impressions', 'content_interactions', 'content_interaction_rate'],
    kpis: ['content_impressions', 'content_interactions', 'content_interaction_rate'],
    aliases: ['Content tracking', 'Impressions', 'Banners', 'Teasers'],
    headline: { kind: 'none' },
  },
  {
    // Tabs are the site's active custom dimensions (CustomDimensionsReport).
    id: 'dimensions',
    label: t('Custom dimensions'),
    icon: Tags,
    tabs: [],
    metrics: ['visitors', 'visits', 'pageviews'],
    kpis: OVERVIEW_KPIS,
    aliases: ['Custom variables', 'Custom properties', 'Props'],
    headline: { kind: 'none' },
  },
  {
    id: 'users',
    label: t('User IDs'),
    icon: UserCheck,
    tabs: [{ id: 'user_id', label: t('User IDs') }],
    metrics: ['user_visits', 'pageviews'],
    kpis: ['users', 'user_visits'],
    aliases: ['User ID', 'Signed-in visitors', 'Logged-in users'],
    headline: { kind: 'none' },
    perm: 'visits:read',
  },
]

/** Overview breakdown cards (§5.6): area + the tabs it shows on the Overview. */
export const OVERVIEW_CARDS: { area: string; title: string; tabs: string[] }[] = [
  { area: 'sources', title: t('Sources'), tabs: ['channel', 'referrer_host', 'utm_campaign'] },
  { area: 'pages', title: t('Pages'), tabs: ['page', 'entry_page', 'title'] },
  { area: 'locations', title: t('Locations'), tabs: ['country', 'region', 'city'] },
  { area: 'devices', title: t('Devices'), tabs: ['device_type', 'browser', 'os'] },
]

/**
 * Totals-row label of dimensions whose visitors and visits count only some actions (catalog
 * Details: page-scoped dimensions count pageviews, event_name reads events). Their total is not the
 * period's visitors KPI, so the row says what it counts ("numbers agree", ui-review).
 */
export const SCOPED_TOTAL: Record<string, string> = {
  page: t('Total with a pageview'),
  url: t('Total with a pageview'),
  title: t('Total with a pageview'),
  page_status: t('Total with a pageview'),
  event_name: t('Total with an event'),
}

export const areaById = (id: string): Area | undefined => AREAS.find((a) => a.id === id)

/** The area a dimension belongs to (for detail links and breadcrumbs). */
export const areaOfDimension = (dimension: string): Area | undefined =>
  AREAS.find((a) => a.tabs.some((entry) => entry.id === dimension))

export const DIMENSION_NAMES: Record<string, string> = {
  page: t('Page'),
  entry_page: t('Entry page'),
  exit_page: t('Exit page'),
  site: t('Website or app'),
  url: 'URL',
  title: t('Page title'),
  host: t('Host'),
  page_status: t('Page status'),
  search_engine: t('Search engine'),
  social_network: t('Social network'),
  referrer_host: t('Referrer'),
  channel: t('Channel'),
  custom_channel: t('Custom channel'),
  utm_source: t('UTM source'),
  utm_medium: t('UTM medium'),
  utm_campaign: t('Campaign'),
  country: t('Country'),
  region: t('Region'),
  city: t('City'),
  device_type: t('Device type'),
  os: 'OS',
  browser: t('Browser'),
  browser_version: t('Browser version'),
  os_version: t('OS version'),
  device_model: t('Device model'),
  screen: t('Screen size'),
  language: t('Language'),
  event_name: 'Event name',
  product_sku: 'SKU',
  product_name: t('Product'),
  product_category: t('Category'),
  search_keyword: t('Search keyword'),
  search_no_result: t('Keyword without results'),
  search_category: t('Search category'),
  content_name: t('Content name'),
  content_piece: t('Content piece'),
  content_target: t('Content target'),
  lcp_rating: t('LCP rating'),
  inp_rating: t('INP rating'),
  cls_rating: t('CLS rating'),
  user_id: t('User ID'),
  signed_in: t('Signed in'),
  app_version: t('App version'),
  app_build: t('Build'),
  platform: t('Platform'),
  network_type: t('Network type'),
  sdk: t('SDK'),
  exception_type: t('Exception type'),
  exception_release: t('Release'),
  exception_env: t('Environment'),
  exception_source: t('Source'),
  exception_route: t('Route'),
  // Websites' word; apps say "Crash group" (screenLabel).
  exception_fingerprint: t('Error group'),
}

/**
 * Names of the custom dimensions loaded so far (props.plan → "Plan"; useCustomDimensions fills it). Other custom
 * properties read as their key (props.plan → plan).
 * ponytail: one module-level map for all sites; two sites naming one key differently show the last loaded name.
 */
export const customDimensionNames = new Map<string, string>()

export const dimensionName = (id: string): string =>
  DIMENSION_NAMES[id] ?? customDimensionNames.get(id) ?? id.replace(/^(visit_)?props\./, '')

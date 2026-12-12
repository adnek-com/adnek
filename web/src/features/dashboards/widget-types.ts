import {
  Activity,
  BarChart3,
  Gauge,
  Globe,
  LineChart,
  type LucideIcon,
  StickyNote,
  Target,
} from 'lucide-react'
import { dimensionName } from '@/lib/areas'
import { lower, t, uiLanguage } from '@/lib/i18n'
import type { Widget, WidgetType } from './dashboards-api'

export interface WidgetTypeDef {
  type: WidgetType
  label: string
  description: string
  icon: LucideIcon
  /** Default size on the 12-column grid. */
  w: number
  h: number
  /** Spec fields of a new widget of this type. */
  defaults: Partial<Widget>
}

/** dashboards.md §4. The order is the picker's. */
export const WIDGET_TYPES: WidgetTypeDef[] = [
  {
    type: 'kpi',
    label: t('Key metrics'),
    description: t('Up to 6 numbers with their change'),
    icon: Gauge,
    w: 12,
    h: 2,
    defaults: { metrics: ['visitors', 'visits', 'pageviews', 'bounce_rate'] },
  },
  {
    type: 'timeseries',
    label: t('Chart over time'),
    description: t('One metric per day, week or month'),
    icon: LineChart,
    w: 8,
    h: 4,
    defaults: { metrics: ['visitors'], interval: 'day' },
  },
  {
    type: 'breakdown',
    label: t('Top list'),
    description: t('The top values of one dimension'),
    icon: BarChart3,
    w: 6,
    h: 6,
    defaults: { dimension: 'channel', metrics: ['visitors'], limit: 10 },
  },
  {
    type: 'map',
    label: t('Map'),
    description: t('A metric by country or region'),
    icon: Globe,
    w: 6,
    h: 6,
    defaults: { metrics: ['visitors'], geo: 'world' },
  },
  {
    type: 'goals',
    label: t('Goals'),
    description: t('Conversions and rate per goal'),
    icon: Target,
    w: 6,
    h: 4,
    defaults: { limit: 5 },
  },
  {
    type: 'realtime',
    label: t('Visitors now'),
    description: t('Visitors in the last 5 minutes'),
    icon: Activity,
    w: 3,
    h: 2,
    defaults: {},
  },
  {
    type: 'text',
    label: t('Note'),
    description: t('Text with headings, lists and links'),
    icon: StickyNote,
    w: 4,
    h: 3,
    defaults: { text: '' },
  },
]

export const typeDef = (item: WidgetType): WidgetTypeDef =>
  WIDGET_TYPES.find((d) => d.type === item) ?? (WIDGET_TYPES[0] as WidgetTypeDef)

/** A short random widget id (unique within a dashboard). */
export const newWidgetId = () => Math.random().toString(36).slice(2, 10)

/** A new widget of a type at its default size (position is set by the caller). */
export function newWidget(type: WidgetType): Widget {
  const d = typeDef(type)
  return { id: newWidgetId(), type, x: 0, y: 0, w: d.w, h: d.h, ...structuredClone(d.defaults) }
}

/** The card title: the widget's own, else one derived from its spec ("Visitors", "Top channels"). */
export function widgetTitle(w: Widget, metricLabel: (id: string) => string): string {
  if (w.title) return w.title
  const m = metricLabel(w.metrics?.[0] ?? 'visitors')
  switch (w.type) {
    case 'kpi':
      return t('Key metrics')
    case 'timeseries':
      return m
    case 'breakdown':
      return t('Top {dimension}', {
        dimension:
          uiLanguage() === 'de'
            ? dimensionName(w.dimension ?? '')
            : lower(plural(dimensionName(w.dimension ?? ''))),
      })
    case 'map':
      return w.geo && w.geo !== 'world' && w.geo !== 'europe'
        ? t('{m} by region', { m })
        : t('{m} by country', { m })
    case 'goals':
      return t('Goals')
    case 'realtime':
      return t('Visitors now')
    default:
      return t('Note')
  }
}

const plural = (s: string) =>
  s.endsWith('y') && !s.endsWith('ey') ? `${s.slice(0, -1)}ies` : s.endsWith('s') ? s : `${s}s`

/** The "Overview" template (dashboards.md §9): the Overview report as a dashboard. */
export function overviewTemplate(): Widget[] {
  const w = (spec: Omit<Widget, 'id'>): Widget => ({ id: newWidgetId(), ...spec })
  return [
    w({
      type: 'kpi',
      x: 0,
      y: 0,
      w: 12,
      h: 2,
      metrics: ['visitors', 'visits', 'pageviews', 'bounce_rate', 'avg_visit_duration'],
    }),
    // §5.13.4 defaults: chart 8, number 4 (F6).
    w({ type: 'timeseries', x: 0, y: 2, w: 8, h: 4, metrics: ['visitors'], interval: 'day' }),
    w({ type: 'realtime', x: 8, y: 2, w: 4, h: 4 }),
    w({
      type: 'breakdown',
      x: 0,
      y: 6,
      w: 6,
      h: 6,
      dimension: 'channel',
      metrics: ['visitors'],
      limit: 10,
    }),
    w({
      type: 'breakdown',
      x: 6,
      y: 6,
      w: 6,
      h: 6,
      dimension: 'page',
      metrics: ['pageviews'],
      limit: 10,
    }),
    // m13: the map and the few device types hug their content (4 rows, not 6).
    w({ type: 'map', x: 0, y: 12, w: 6, h: 4, metrics: ['visitors'], geo: 'world' }),
    w({
      type: 'breakdown',
      x: 6,
      y: 12,
      w: 6,
      h: 4,
      dimension: 'device_type',
      metrics: ['visitors'],
      limit: 10,
    }),
  ]
}

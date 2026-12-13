import { Link, useRouterState } from '@tanstack/react-router'
import { RadioGroup as R } from 'radix-ui'
import { useEffect, useId, useState } from 'react'
import { useShell } from '@/components/layout/shell-context'
import { Aside, FactList, FormPage, Group, Row } from '@/components/settings/page'
import { Button } from '@/components/ui/button'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { changeLanguage, useMe } from '@/features/iam/api'
import { firstDayOfWeek } from '@/lib/calendar'
import { countryName, formatDay, formatDayRange, formatRatio } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import {
  currentLocale,
  isUiLanguage,
  localeSettings,
  ownLanguageName,
  regionOf,
  setLocaleSettings,
  UI_LANGUAGES,
} from '@/lib/locale'
import { setSingleKeysEnabled, singleKeysEnabled } from '@/lib/shortcuts'
import {
  type Density,
  setDensity,
  setThemePreference,
  type ThemePreference,
  useDensity,
  useIsDark,
  useThemePreference,
} from '@/lib/theme'
import { cn } from '@/lib/utils'
import { useCurrentSite } from './panes'

/** Announces instant changes ("Theme: Dark") to screen readers (settings.md §6 commit-per-control). */
function useAnnounce() {
  const [msg, setMsg] = useState('')
  const node = (
    <p aria-live="polite" className="sr-only">
      {msg}
    </p>
  )
  return [node, setMsg] as const
}

/**
 * You › Preferences (settings.md §7, T2): Appearance, Language & region, Keyboard, all
 * commit-per-control; anchors #appearance #language #keyboard (old pane URLs redirect here). Aside:
 * the format preview.
 */
export function PreferencesPane() {
  const [live, announce] = useAnnounce()
  const hash = useRouterState({ select: (s) => s.location.hash })
  useEffect(() => {
    const id = hash.replace(/^#/, '')
    if (id) document.getElementById(id)?.scrollIntoView({ block: 'start' })
  }, [hash])
  return (
    <FormPage
      title={t('Preferences')}
      lede={t('Applies to this browser right away.')}
      aside={
        <Aside title={t('Preview with your format')}>
          <div className="rounded-lg border bg-card px-(--card-p) py-3">
            <FormatPreview />
          </div>
          <p className="text-callout text-fg-muted">
            {t('Motion and contrast follow your system settings.')}
          </p>
        </Aside>
      }
    >
      {live}
      <Appearance announce={announce} />
      <Language />
      <Keyboard announce={announce} />
    </FormPage>
  )
}

const THEMES: { value: ThemePreference; label: string }[] = [
  { value: 'system', label: t('System') },
  { value: 'light', label: t('Light') },
  { value: 'dark', label: t('Dark') },
]

/** 132 × 84 thumbnail of the shell, drawn with the real light/dark tokens. */
function Thumb({ mode }: { mode: 'light' | 'dark' }) {
  return (
    <span className={cn(mode, 'absolute inset-0 flex bg-background p-1.5 text-fg')}>
      <span className="flex w-7 flex-col gap-1 border-r pt-3 pr-1">
        <span className="h-1 rounded-full bg-fg-subtle" />
        <span className="h-1 w-4 rounded-full bg-border-strong" />
        <span className="h-1 w-5 rounded-full bg-border-strong" />
      </span>
      <span className="flex flex-1 flex-col gap-1 pl-1.5">
        <span className="h-1.5 w-10 rounded-full bg-fg-muted" />
        <span className="h-5 rounded-sm border bg-card" />
        <span className="flex flex-1 gap-1">
          <span className="flex-1 rounded-sm border bg-card" />
          <span className="flex-1 rounded-sm border bg-card" />
        </span>
      </span>
    </span>
  )
}

/** Theme tiles: a real radiogroup (one Tab stop, ←/→ move and apply). */
function ThemeTiles({ onChange }: { onChange: (label: string) => void }) {
  const theme = useThemePreference()
  return (
    <R.Root
      aria-label={t('Theme')}
      value={theme}
      onValueChange={(v) => {
        setThemePreference(v as ThemePreference)
        onChange(t('Theme: {label}', { label: THEMES.find((item) => item.value === v)?.label }))
      }}
      orientation="horizontal"
      className="flex flex-wrap gap-4"
    >
      {THEMES.map((item) => (
        <R.Item
          key={item.value}
          value={item.value}
          aria-label={item.label}
          className="group flex flex-col items-center gap-2 rounded-lg outline-offset-4"
        >
          <span className="relative block h-21 w-33 overflow-hidden rounded-md border group-hover:border-border-strong group-data-[state=checked]:outline-2 group-data-[state=checked]:outline-offset-2 group-data-[state=checked]:outline-primary">
            {item.value === 'system' ? (
              <>
                <Thumb mode="light" />
                <span className="absolute inset-0 [clip-path:polygon(100%_0,100%_100%,0_100%)]">
                  <Thumb mode="dark" />
                </span>
              </>
            ) : (
              <Thumb mode={item.value} />
            )}
          </span>
          <span className="flex items-center gap-1.5 text-body text-fg">
            <span
              aria-hidden="true"
              className="flex size-3.5 items-center justify-center rounded-full border border-border-input group-data-[state=checked]:border-primary"
            >
              <R.Indicator className="size-2 rounded-full bg-primary" />
            </span>
            {item.label}
          </span>
        </R.Item>
      ))}
    </R.Root>
  )
}

function Appearance({ announce }: { announce: (msg: string) => void }) {
  const theme = useThemePreference()
  const density = useDensity()
  const dark = useIsDark()
  return (
    <Group id="appearance" title={t('Appearance')}>
      <Row label={t('Theme')} stacked>
        <ThemeTiles onChange={announce} />
        <p className="text-callout text-fg-muted">
          {theme === 'system'
            ? dark
              ? t(
                  'Follows your system. Currently dark, because your operating system uses dark mode.',
                )
              : t(
                  'Follows your system. Currently light, because your operating system uses light mode.',
                )
            : theme === 'dark'
              ? t('Always dark, whatever your system uses.')
              : t('Always light, whatever your system uses.')}
        </p>
      </Row>
      <Row
        label={t('Density')}
        description={t('Compact fits more table rows. Touch screens always keep 44 px targets.')}
      >
        <SegmentedControl<Density>
          label={t('Density')}
          value={density}
          onValueChange={(v) => {
            setDensity(v)
            announce(v === 'compact' ? t('Density: Compact') : t('Density: Comfortable'))
          }}
          options={[
            { value: 'comfortable', label: t('Comfortable') },
            { value: 'compact', label: t('Compact') },
          ]}
        />
      </Row>
    </Group>
  )
}

const REGIONS = [
  'US',
  'GB',
  'DE',
  'AT',
  'CH',
  'FR',
  'NL',
  'ES',
  'IT',
  'PL',
  'SE',
  'CA',
  'AU',
  'IN',
  'JP',
]
const REGION_KEY = 'adnek_region'

function Language() {
  const id = useId()
  const me = useMe()
  const site = useCurrentSite()
  const s = localeSettings()
  const browser = regionOf(navigator.language)
  let stored: string | null = null
  try {
    stored = localStorage.getItem(REGION_KEY)
  } catch {
    stored = null
  }
  const names = new Intl.DisplayNames([s.uiLanguage], { type: 'region' })
  const regions = [...new Set(REGIONS.filter((r) => r !== browser))]
  function apply(region: string | null) {
    try {
      if (region === null) localStorage.removeItem(REGION_KEY)
      else setLocaleSettings({ ...s, region })
    } catch {
      // Storage blocked: nothing to persist.
    }
    // Formatters are module-cached per locale; a reload applies the new format everywhere at once.
    window.location.reload()
  }
  return (
    <Group
      id="language"
      title={t('Language & region')}
      footer={
        site &&
        tr('Times follow the time zone of each website or app. {name} uses {timezone} ({link}).', {
          name: site.name,
          timezone: site.timezone || 'UTC',
          link: (
            <Link
              to="/settings/$pane"
              params={{ pane: 'general' }}
              className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('{name} › General', { name: site.name })}
            </Link>
          ),
        })
      }
    >
      <Row
        label={t('Language')}
        description={t('Also the language of your emails.')}
        htmlFor={`${id}-lang`}
      >
        <Select
          id={`${id}-lang`}
          value={s.uiLanguage}
          onValueChange={(v) => {
            if (isUiLanguage(v)) void changeLanguage(v, !!me.data?.user)
          }}
          options={UI_LANGUAGES.map((l) => ({ value: l, label: ownLanguageName(l) }))}
        />
      </Row>
      <Row
        label={t('Region format')}
        description={t('Numbers, dates and the first day of the week.')}
        htmlFor={`${id}-region`}
      >
        <Select
          id={`${id}-region`}
          value={stored ?? 'auto'}
          onValueChange={(v) => apply(v === 'auto' ? null : v === 'none' ? '' : v)}
          options={[
            {
              value: 'auto',
              label: t('Automatic ({value})', { value: names.of(browser || 'US') ?? browser }),
            },
            ...regions.map((r) => ({ value: r, label: names.of(r) ?? r })),
            { value: 'none', label: t('No region') },
          ]}
        />
      </Row>
    </Group>
  )
}

/** Number, date, week start, range and country in the current format. */
function FormatPreview() {
  const s = localeSettings()
  const today = new Date().toISOString().slice(0, 10)
  const { locale } = currentLocale()
  // 2026-11-02 is a Monday; firstDayOfWeek returns 1 = Monday … 7 = Sunday.
  const dayName = new Intl.DateTimeFormat(s.uiLanguage, {
    weekday: 'long',
    timeZone: 'UTC',
  }).format(new Date(Date.UTC(2026, 10, 1 + firstDayOfWeek(locale))))
  return (
    <FactList
      className="[&_dd]:text-left"
      facts={[
        {
          label: t('Number'),
          value: `${t('{count} visitors', { count: 23129 })} · ${formatRatio(3.6)}`,
        },
        { label: t('Date'), value: formatDay(today, 'tooltip') },
        { label: t('Week'), value: t('starts {dayName}', { dayName }) },
        {
          label: t('Range'),
          value: formatDayRange('2026-11-10', '2026-12-09', { withYear: true }),
        },
        { label: t('Country'), value: countryName('DE') },
      ]}
    />
  )
}

function Keyboard({ announce }: { announce: (msg: string) => void }) {
  const shell = useShell()
  const [on, setOn] = useState(singleKeysEnabled)
  return (
    <Group id="keyboard" title={t('Keyboard')}>
      {/* The whole 44 px row is the switch's label, so it is the touch target. */}
      <label
        htmlFor="single-keys"
        className="flex min-h-(--set-row) cursor-pointer items-center justify-between gap-6 px-(--card-p) py-2"
      >
        <span className="flex min-w-0 flex-col">
          <span className="text-body font-medium text-fg">{t('Single-key shortcuts')}</span>
          <span className="text-callout text-fg-muted">
            {t('Letters like d, f and g o. Shortcuts with Ctrl or ⌘ always work.')}
          </span>
        </span>
        <input
          id="single-keys"
          type="checkbox"
          role="switch"
          aria-checked={on}
          checked={on}
          onChange={(e) => {
            setOn(e.target.checked)
            setSingleKeysEnabled(e.target.checked)
            announce(
              e.target.checked ? t('Single-key shortcuts on') : t('Single-key shortcuts off'),
            )
          }}
          className="h-6 w-10 shrink-0 cursor-pointer appearance-none rounded-full border border-border-input bg-muted transition-colors duration-150 before:block before:size-5 before:translate-x-0 before:rounded-full before:bg-card before:shadow-xs before:transition-transform checked:border-primary checked:bg-primary checked:before:translate-x-4 motion-reduce:transition-none motion-reduce:before:transition-none"
        />
      </label>
      <Row label={t('All shortcuts')}>
        <Button variant="ghost" onClick={() => shell?.openShortcuts()} aria-keyshortcuts="Shift+/">
          {t('Open')}
          <kbd className="rounded-xs bg-subtle px-1.5 font-mono text-caption text-fg-subtle">?</kbd>
        </Button>
      </Row>
    </Group>
  )
}

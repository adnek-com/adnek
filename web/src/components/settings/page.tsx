import { Link, useRouterState } from '@tanstack/react-router'
import { AlertTriangle, Check, ChevronLeft, ChevronRight, Search, X } from 'lucide-react'
import type * as React from 'react'
import { createContext, useContext, useEffect, useId, useRef, useState } from 'react'
import { Page } from '@/components/layout/page'
import { Toolbar } from '@/components/layout/toolbar'
import { Button, buttonVariants } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { SheetDock } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Input } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { t } from '@/lib/i18n'
import { useMediaQuery, useReducedMotion } from '@/lib/media'
import { cn } from '@/lib/utils'

/* settings.md §3 as amended by ui-refinement-v3 §2.1–§2.5: every pane is one `wide` page (max
   72rem, always centred) that holds the head row too, so head actions end at the content edge.
   Breakpoints are by the page container's width: aside, section nav and sheet docking from 64rem.
   Rhythm: head → first content 16, section header → card 8, card → footnote 8, section → section 24. */

/**
 * The row control column (D17): 16rem, at most half the row, right-aligned. A control that needs
 * more may grow to 60 % instead of spilling out of the card.
 *
 * Below a 48rem container (phones) the row wraps instead (§5.13.2): the text keeps at least 11rem
 * and a control that doesn't fit beside it (wider than ~7.5rem at 390 px: a segmented control, a
 * number with its unit, "Get the snippet") drops below the text at full row width. Selects and
 * text inputs always drop below. Small buttons stay inline. The text grows 999× faster than the
 * control, so an inline control keeps its own width while a wrapped one fills its line.
 */
export const ROW_CONTROL = cn(
  'w-fit max-w-[60%] @min-[48rem]/page:min-w-[min(var(--set-control),50%)]',
  '@max-[48rem]/page:max-w-full @max-[48rem]/page:grow @max-[48rem]/page:justify-start',
  '@max-[48rem]/page:has-[select,textarea,[role=combobox],input:not([type=checkbox],[type=radio],[type=hidden])]:basis-full',
)
const ROW_WRAP = '@max-[48rem]/page:flex-wrap @max-[48rem]/page:gap-x-4 @max-[48rem]/page:gap-y-2'
const ROW_TEXT = '@max-[48rem]/page:grow-[999] @max-[48rem]/page:basis-44'

export interface PageHeadProps {
  /** h1 (the pane name). */
  title: string
  /** One sentence, `text-callout --fg-muted`, max 40rem. */
  lede?: React.ReactNode
  /** Head-row actions (T3: the one primary action). */
  actions?: React.ReactNode
  /** Server errors: a danger Banner under the head row (§8). */
  banner?: React.ReactNode
  /** §8 read-only: "You can view these settings. Ask an admin to change them." */
  readOnly?: boolean
}

/**
 * Head row (inside the page container), lede 8 px under it, banner, then 16 px to the content
 * (Toolbar's rhythm, v3 §2.5). Below 768 a "‹ Settings" link leads back to the overview.
 */
/** A settings section (UX-09): the h1 and its panes as tabs; provided by SettingsPage. */
export interface PaneSectionValue {
  title: string
  tabs: { id: string; label: string; current: boolean }[]
}
export const PaneSection = createContext<PaneSectionValue | undefined>(undefined)
/** The item a site pane belongs to ("sprona.app"): the head reads "sprona.app › General". */
export const PaneScope = createContext<string | undefined>(undefined)

/**
 * The section's panes as underline tabs (links: each pane keeps its URL) right under the head row.
 * One line that scrolls sideways when the tabs don't fit (phones), with the current tab scrolled in.
 */
function SectionTabs({ section }: { section: PaneSectionValue }) {
  const ref = useRef<HTMLElement>(null)
  const current = section.tabs.find((tab) => tab.current)?.id
  // biome-ignore lint/correctness/useExhaustiveDependencies: re-run when the current tab changes.
  useEffect(() => {
    const nav = ref.current
    const tab = nav?.querySelector<HTMLElement>('[aria-current=page]')
    // Horizontal only: scrollIntoView would also scroll the page.
    if (nav && tab && tab.offsetLeft + tab.offsetWidth > nav.clientWidth)
      nav.scrollLeft = tab.offsetLeft
  }, [current])
  return (
    <nav
      ref={ref}
      aria-label={section.title}
      className="relative flex max-w-full gap-x-5 overflow-x-auto border-b [scrollbar-width:none]"
    >
      {section.tabs.map((tab) => (
        <Link
          key={tab.id}
          to="/settings/$pane"
          params={{ pane: tab.id }}
          aria-current={tab.current ? 'page' : undefined}
          className={cn(
            'relative inline-flex min-h-(--tab-h) shrink-0 items-center rounded-sm px-0.5 text-body font-medium whitespace-nowrap text-fg-muted',
            'hover:text-fg focus-visible:-outline-offset-2',
            'after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:rounded-full after:bg-transparent',
            'aria-[current=page]:text-fg aria-[current=page]:after:bg-primary',
          )}
        >
          {tab.label}
        </Link>
      ))}
    </nav>
  )
}

function PageHead({ title: own, lede, actions, banner, readOnly }: PageHeadProps) {
  const phone = !useMediaQuery('(min-width: 768px)')
  const section = useContext(PaneSection)
  const scope = useContext(PaneScope)
  const title = section?.title ?? own
  return (
    <>
      {phone && title !== 'Settings' && (
        <Link
          to="/settings"
          activeOptions={{ exact: true }}
          className="inline-flex min-h-11 items-center gap-0.5 rounded-sm pr-2 text-body text-fg-muted hover:text-fg"
        >
          <ChevronLeft aria-hidden="true" className="size-4" />
          {t('Settings')}
        </Link>
      )}
      <Toolbar
        title={title}
        crumbs={scope ? [{ label: scope, link: { to: '/settings' } }, { label: title }] : undefined}
        actions={actions}
        banner={banner}
        tabs={section && <SectionTabs section={section} />}
        lede={
          (lede || readOnly) && (
            <div data-lede className="flex flex-col gap-1">
              {lede && <p>{lede}</p>}
              {readOnly && <ReadOnlyNote />}
            </div>
          )
        }
      />
    </>
  )
}

export function ReadOnlyNote() {
  return (
    <p className="text-callout text-fg-muted">
      {t('You can view these settings. Ask an admin to change them.')}
    </p>
  )
}

// ── T1 Overview ──────────────────────────────────────────────────────────────────────────────

/**
 * T1 (v3 D4): `attention` (the "Needs attention" card, hidden when it has no rows), then one card per
 * scope, full width in one stack: no column is ever left empty and no card stretches beside a shorter one.
 */
export function SettingsOverview({
  attention,
  cards,
  ...head
}: PageHeadProps & {
  attention?: React.ReactNode
  cards: React.ReactNode
}) {
  return (
    <Page width="wide">
      <PageHead {...head} />
      <div className="flex flex-col gap-4">
        {attention}
        {cards}
      </div>
    </Page>
  )
}

/** One scope: name (`text-title2`) + context, then `FactRow`s. */
export function OverviewGroup({
  name,
  context,
  className,
  children,
}: {
  name: string
  context?: React.ReactNode
  className?: string
  children: React.ReactNode
}) {
  const id = useId()
  return (
    <Card as="section" clip aria-labelledby={id} className={className}>
      <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 px-(--card-p) pt-3.5 pb-1.5">
        <h2 id={id} className="text-title2 text-fg">
          {name}
        </h2>
        {context && <p className="min-w-0 truncate text-callout text-fg-subtle">{context}</p>}
      </div>
      <ul>{children}</ul>
    </Card>
  )
}

/**
 * good ✓ / live ● (`--success`), attention ⚠ (`--warning`), broken ✕ (`--danger`). Status is never
 * colour alone: every toned part has a mark and words.
 */
export type FactTone = 'good' | 'live' | 'attention' | 'broken'
export type FactPart = string | { text: string; tone: FactTone }

const MARK: Record<FactTone, string> = { good: '✓', live: '●', attention: '⚠', broken: '✕' }

/** Plain text of a fact line ("● Receiving events · 2 min ago"), for titles and tests. */
export const factText = (parts: FactPart[]) =>
  parts.map((p) => (typeof p === 'string' ? p : `${MARK[p.tone]} ${p.text}`)).join(' · ')

const toneClass: Record<FactTone, string> = {
  good: 'text-success',
  live: 'text-success',
  attention: 'text-warning-subtle-fg',
  broken: 'text-danger',
}

function FactMark({ tone }: { tone: FactTone }) {
  const cls = 'mr-1 inline size-3.5 align-[-2px]'
  if (tone === 'live')
    return (
      <span
        aria-hidden="true"
        className="mr-1.5 inline-block size-1.5 rounded-full bg-current align-middle"
      />
    )
  const Icon = tone === 'good' ? Check : tone === 'attention' ? AlertTriangle : X
  return <Icon aria-hidden="true" className={cls} />
}

export function Fact({ parts }: { parts: FactPart[] }) {
  return (
    <>
      {parts.map((p, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: parts are positional and never reorder.
        <span key={i}>
          {i > 0 && ' · '}
          {typeof p === 'string' ? (
            p
          ) : (
            <span className={toneClass[p.tone]}>
              <FactMark tone={p.tone} />
              {p.text}
            </span>
          )}
        </span>
      ))}
    </>
  )
}

/** 2-step verification: "✓ On" / "⚠ Off", never colour alone. */
export function TwoStep({ on }: { on: boolean }) {
  return (
    <Fact parts={[on ? { text: t('On'), tone: 'good' } : { text: t('Off'), tone: 'attention' }]} />
  )
}

/** §8 loading: rows as skeleton bars at their final height. */
export function SkeletonRows({ rows = 3 }: { rows?: number }) {
  return (
    <div aria-busy="true">
      {['a', 'b', 'c', 'd'].slice(0, rows).map((k) => (
        <div
          key={k}
          className="flex h-(--set-row) items-center border-t px-(--card-p) first:border-t-0"
        >
          <Skeleton className="h-4 w-full" />
        </div>
      ))}
    </div>
  )
}

/** A link row: label, one right-aligned fact line (ellipsizes), chevron. Min 40 px. */
export function FactRow({
  pane,
  label,
  fact,
  loading = false,
}: {
  pane: string
  label: string
  fact?: FactPart[]
  loading?: boolean
}) {
  return (
    <li className="border-t first:border-t-0">
      <Link
        to="/settings/$pane"
        params={{ pane }}
        className="grid min-h-10 grid-cols-[minmax(9rem,14rem)_1fr_auto] items-center gap-4 px-(--card-p) py-1.5 hover:bg-muted focus-visible:-outline-offset-2 pointer-coarse:min-h-11"
      >
        <span className="min-w-0 text-body text-fg">{label}</span>
        <span
          title={fact?.length ? factText(fact) : undefined}
          // m16: on phones a long fact ("⚠ 2 without 2-step verification") wraps, never cut.
          className="min-w-0 truncate text-callout text-fg-muted tabular-nums max-md:whitespace-normal"
        >
          {loading ? (
            <Skeleton className="h-3 w-32" />
          ) : fact?.length ? (
            <Fact parts={fact} />
          ) : null}
        </span>
        <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 text-fg-subtle" />
      </Link>
    </li>
  )
}

// ── T2 Form + aside ──────────────────────────────────────────────────────────────────────────

/**
 * The two-column frame of T2 and T4 (design-system §5.13.2 "Column rule"): a banner row and the
 * form column on the left, the aside or section nav on the right from 64rem. There is deliberately
 * **no full-width slot**: every section, table and footnote shares the form column's edges and
 * nothing runs under the side column. A pane that needs a full-width table is a `CollectionPage`.
 * The banner is its own row, so the side column's first line shares the first section header's top.
 * Below 64rem everything is one column, 24 px apart (the side column folds after the form).
 */
const SIDE_COLS = {
  aside: '@min-[64rem]/page:grid-cols-[minmax(0,1fr)_var(--set-aside)]',
  nav: '@min-[64rem]/page:grid-cols-[minmax(0,1fr)_var(--set-nav)]',
}

function TwoColumns({
  side,
  sideKind,
  banner,
  children,
}: {
  side?: React.ReactNode
  sideKind: 'aside' | 'nav'
  banner?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <div className={cn('grid items-start gap-x-(--set-gap) gap-y-6', SIDE_COLS[sideKind])}>
      {banner && (
        <div data-col="banner" className="min-w-0 @min-[64rem]/page:col-start-1">
          {banner}
        </div>
      )}
      <div data-col="form" className="flex min-w-0 flex-col gap-6 @min-[64rem]/page:col-start-1">
        {children}
      </div>
      {side && (
        <div
          data-col={sideKind}
          className={cn(
            'min-w-0 flex-col gap-6 @min-[64rem]/page:sticky @min-[64rem]/page:top-[calc(var(--toolbar-h)+1rem)] @min-[64rem]/page:col-start-2',
            // The section nav is desktop-only; the aside folds after the form.
            sideKind === 'nav' ? 'hidden @min-[64rem]/page:flex' : 'flex',
          )}
        >
          {side}
        </div>
      )}
    </div>
  )
}

/**
 * T2 (v3 §2.2): sections (children) in a fluid form column + an `aside` (20rem, sticky) from 64rem;
 * below, the aside folds after the form. Page banners sit above the form column.
 */
export function FormPage({
  aside,
  banner,
  children,
  ...head
}: PageHeadProps & { aside?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <Page width="wide">
      <PageHead {...head} />
      <TwoColumns side={aside} sideKind="aside" banner={banner}>
        {children}
      </TwoColumns>
    </Page>
  )
}

/**
 * A plain aside column block (not a card): heading, then facts (`FactList`), one paragraph, and an
 * optional status line under a hairline. The only card allowed in an aside is a content preview.
 */
export function Aside({
  title,
  status,
  children,
}: {
  title: string
  status?: React.ReactNode
  children?: React.ReactNode
}) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="flex flex-col gap-3">
      <h2 id={id} className="text-headline text-fg-muted">
        {title}
      </h2>
      {children}
      {status && <div className="border-t pt-3 text-callout">{status}</div>}
    </section>
  )
}

/** Facts as a `dl`: labels `--fg-subtle`, values right-aligned, tabular. */
export function FactList({
  facts,
  className,
}: {
  facts: { label: string; value: React.ReactNode }[]
  className?: string
}) {
  return (
    <dl
      className={cn(
        'grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-1.5 text-callout',
        className,
      )}
    >
      {facts.map((f) => (
        <div key={f.label} className="contents">
          <dt className="text-fg-subtle">{f.label}</dt>
          <dd className="min-w-0 truncate text-right text-fg tabular-nums">{f.value}</dd>
        </div>
      ))}
    </dl>
  )
}

/**
 * A titled block of a pane: `h2` (`text-headline --fg-muted`, focusable for the section nav and
 * focus rescue), free content, an optional footnote. Anchor target via `id`.
 */
export function Section({
  id,
  title,
  actions,
  footnote,
  children,
  className,
}: {
  id?: string
  title?: string
  /** Trailing header actions, e.g. "Add passkey". */
  actions?: React.ReactNode
  footnote?: React.ReactNode
  children: React.ReactNode
  className?: string
}) {
  const auto = useId()
  const hid = `${id ?? auto}-title`
  return (
    <section
      id={id}
      aria-labelledby={title ? hid : undefined}
      className={cn('scroll-mt-[calc(var(--toolbar-h)+1rem)]', className)}
    >
      {title && (
        <div className="mb-2 flex items-center justify-between gap-4">
          <h2 id={hid} tabIndex={-1} className="text-headline text-fg-muted">
            {title}
          </h2>
          {actions}
        </div>
      )}
      {children}
      {footnote && <p className="mt-2 text-callout text-fg-muted">{footnote}</p>}
    </section>
  )
}

/** A section card of rows (1 px `--border` between rows). `danger`: the danger-zone border. */
export function Group({
  id,
  title,
  footer,
  actions,
  danger = false,
  children,
}: {
  id?: string
  title?: string
  footer?: React.ReactNode
  actions?: React.ReactNode
  danger?: boolean
  children: React.ReactNode
}) {
  return (
    <Section id={id} title={title} footnote={footer} actions={actions}>
      <Card clip className={danger ? 'border-danger-border' : undefined}>
        {children}
      </Card>
    </Section>
  )
}

/** The last section of a T2 pane. Its button is `DangerButton`; the filled one is only in the alert. */
export function DangerZone({
  title = t('Danger zone'),
  children,
}: {
  title?: string
  children: React.ReactNode
}) {
  return (
    <Group title={title} danger>
      {children}
    </Group>
  )
}

/** Quiet destructive button at rest: secondary with `--danger` text and a 50 % danger border. */
export function DangerButton({ className, ...props }: React.ComponentProps<typeof Button>) {
  return (
    <Button
      variant="secondary"
      className={cn('border-danger-border text-danger hover:bg-danger-subtle', className)}
      {...props}
    />
  )
}

/**
 * 44 px row: label (+ description) left, control right; hairline between rows. Inset `--card-p`,
 * the same as DataTable cells and inline empty states (§5.13.5), so text lines up across cards.
 */
export function Row({
  label,
  description,
  children,
  htmlFor,
  stacked = false,
}: {
  label: string
  description?: React.ReactNode
  children?: React.ReactNode
  htmlFor?: string
  stacked?: boolean
}) {
  const Label = htmlFor ? 'label' : 'span'
  return (
    <div
      className={cn(
        'flex min-h-(--set-row) gap-6 border-t px-(--card-p) py-2 first:border-t-0',
        stacked ? 'flex-col gap-3 py-3' : cn('items-center justify-between', ROW_WRAP),
      )}
    >
      <div className={cn('flex min-w-0 flex-1 flex-col', !stacked && ROW_TEXT)}>
        <Label
          htmlFor={htmlFor}
          className={cn('text-body text-fg', (description || stacked) && 'font-medium')}
        >
          {label}
        </Label>
        {description && <span className="text-callout text-fg-muted">{description}</span>}
      </div>
      {children &&
        (stacked ? (
          children
        ) : (
          <div className={cn('flex shrink-0 items-center justify-end gap-2', ROW_CONTROL)}>
            {children}
          </div>
        ))}
    </div>
  )
}

export function Value({ children }: { children: React.ReactNode }) {
  return (
    <span className="min-w-0 truncate text-right text-body text-fg-muted tabular-nums">
      {children}
    </span>
  )
}

// ── States (§8) ──────────────────────────────────────────────────────────────────────────────

/**
 * §8 no access, in place of the content: lock, "<Pane> needs <reason>.", and Sign in when the reason
 * is the token sign-in. The ledger row stays.
 */
export function NoAccess({
  pane,
  reason,
  signIn = false,
  children,
}: {
  pane: string
  /** "a browser sign-in", "the admin role" … */
  reason: string
  signIn?: boolean
  children?: React.ReactNode
}) {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  return (
    <EmptyState
      size="page"
      title={t('{pane} needs {reason}', { pane, reason })}
      action={
        signIn && (
          <Link
            to="/login"
            search={{ redirect: pathname }}
            className={buttonVariants({ variant: 'secondary' })}
          >
            {t('Sign in')}
          </Link>
        )
      }
    >
      {children}
    </EmptyState>
  )
}

// ── T3 Collection ────────────────────────────────────────────────────────────────────────────

export interface CollectionFilter<V extends string> {
  value: V
  onChange: (v: V) => void
  /** "All 7 · Active 6 · Invited 1". */
  options: { value: V; label: string; count?: number }[]
  label?: string
}

/**
 * T3: head + the one primary action, lede, toolbar (search from 10 rows, status filter with
 * counts), the table (children) in one card, footnote; all span the container. `sheet` is the item
 * sheet (`<Sheet>` + `<SheetContent>`): from 64rem it docks as a second column (v3 §2.10).
 */
export function CollectionPage<V extends string = string>({
  action,
  search,
  filter,
  toolbar,
  footnote,
  sheet,
  empty,
  children,
  ...head
}: Omit<PageHeadProps, 'actions'> & {
  action?: React.ReactNode
  /** Shown once the collection has ≥ 10 rows. */
  search?: { value: string; onChange: (v: string) => void; label: string; rows: number }
  filter?: CollectionFilter<V>
  /** Extra toolbar content (trailing). */
  toolbar?: React.ReactNode
  footnote?: React.ReactNode
  sheet?: React.ReactNode
  /**
   * §5.13.7 (UX-13): a module never used renders its `page` empty state (no card, no toolbar),
   * like Goals and Dashboards in the reports. Pass it only while the collection is empty.
   */
  empty?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <Page width="wide">
      <PageHead {...head} actions={action} />
      <SheetDock sheet={sheet}>
        {empty}
        {/* Children stay mounted while `empty` shows: the create dialogs live in them (portaled). */}
        <div hidden={!!empty}>
          <CollectionToolbar search={search} filter={filter} toolbar={toolbar} />
          <Card clip>{children}</Card>
          {footnote && <p className="mt-2 text-callout text-fg-muted">{footnote}</p>}
        </div>
      </SheetDock>
    </Page>
  )
}

/** The T3 toolbar: search from 10 rows, the status filter with counts, trailing extras. Also on All sites. */
export function CollectionToolbar<V extends string = string>({
  search,
  filter,
  toolbar,
}: {
  search?: { value: string; onChange: (v: string) => void; label: string; rows: number }
  filter?: CollectionFilter<V>
  toolbar?: React.ReactNode
}) {
  const showSearch = search && (search.rows >= 10 || search.value !== '')
  // A leading "all" option (count = sum of the others) with fewer than two non-empty statuses
  // cannot narrow anything, so the chips are noise. Other filters (Active · Archived) stay.
  const [first, ...rest] = filter?.options ?? []
  const sum = rest.reduce((n, o) => n + (o.count ?? Number.NaN), 0)
  const hasAll = first?.value === 'all' && first.count === sum
  const showFilter =
    filter && (!hasAll || filter.value !== first?.value || rest.filter((o) => o.count).length > 1)
  if (!showSearch && !showFilter && !toolbar) return null
  return (
    <div className="mb-2 flex flex-wrap items-center gap-3">
      {showSearch && (
        <div className="relative w-72 max-w-full">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg-subtle"
          />
          <Input
            type="search"
            aria-label={search.label}
            placeholder={`${search.label}…`}
            value={search.value}
            onChange={(e) => search.onChange(e.target.value)}
            className="pl-8"
          />
        </div>
      )}
      {filter && showFilter && (
        <SegmentedControl<V>
          label={filter.label ?? t('Status')}
          value={filter.value}
          onValueChange={filter.onChange}
          options={filter.options.map((o) => ({
            value: o.value,
            label: o.count === undefined ? o.label : `${o.label} ${o.count}`,
          }))}
        />
      )}
      {toolbar && <div className="ml-auto flex items-center gap-2">{toolbar}</div>}
    </div>
  )
}

// ── T4 Long form + section nav ───────────────────────────────────────────────────────────────

export interface NavSection {
  id: string
  title: string
}

/**
 * "On this page": the current section (IntersectionObserver) gets aria-current="location"; a click
 * scrolls (instantly under reduced motion) and moves focus to the section heading.
 */
export function SectionNav({
  sections,
  className,
}: {
  sections: NavSection[]
  className?: string
}) {
  const [current, setCurrent] = useState(sections[0]?.id)
  const reduced = useReducedMotion()
  const key = sections.map((s) => s.id).join(' ')
  useEffect(() => {
    if (typeof IntersectionObserver !== 'function') return
    const ids = key.split(' ')
    const visible = new Map<string, boolean>()
    const io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) visible.set(e.target.id, e.isIntersecting)
        const first = ids.find((id) => visible.get(id))
        if (first) setCurrent(first)
      },
      { rootMargin: '-64px 0px -50% 0px' },
    )
    for (const id of ids) {
      const el = document.getElementById(id)
      if (el) io.observe(el)
    }
    return () => io.disconnect()
  }, [key])
  function go(id: string) {
    const el = document.getElementById(id)
    if (!el) return
    el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' })
    el.querySelector<HTMLElement>('h2, h3')?.focus({ preventScroll: true })
    setCurrent(id)
    history.replaceState(history.state, '', `#${id}`)
  }
  return (
    <nav aria-label={t('On this page')} className={className}>
      <p className="mb-2 pl-2 text-headline text-fg-muted">{t('On this page')}</p>
      <ul className="flex flex-col">
        {sections.map((s) => (
          <li key={s.id}>
            <a
              href={`#${s.id}`}
              aria-current={current === s.id ? 'location' : undefined}
              onClick={(e) => {
                e.preventDefault()
                go(s.id)
              }}
              className={cn(
                'block rounded-sm py-1 pr-3 pl-2 text-callout hover:bg-muted focus-visible:-outline-offset-2',
                current === s.id ? 'current-tick font-semibold text-fg' : 'text-fg-muted',
              )}
            >
              {s.title}
            </a>
          </li>
        ))}
      </ul>
    </nav>
  )
}

/**
 * T4: long form (children: `Section`s with the `sections` ids, tables included) + the section nav
 * from 64rem. Every section stays in the form column; nothing spans under the nav (§5.13.2).
 */
export function LongFormPage({
  sections,
  banner,
  children,
  ...head
}: PageHeadProps & { sections: NavSection[]; children: React.ReactNode }) {
  return (
    <Page width="wide">
      <PageHead {...head} />
      <TwoColumns side={<SectionNav sections={sections} />} sideKind="nav" banner={banner}>
        {children}
      </TwoColumns>
    </Page>
  )
}

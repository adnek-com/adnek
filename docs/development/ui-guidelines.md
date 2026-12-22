# UI guidelines

The rules every change to `web/` must follow. Many are enforced by `web/src/design-rules.test.ts`; the rest are
checked in review. When in doubt, copy an existing page that does the same thing.

## Principles

- **Numbers first.** A view leads with the figure that answers its question (value and change); charts and tables
  follow. Chrome stays quieter than data: one hairline per container, no decorative fills.
- **Colour is for data.** The interface is monochrome. Colour appears only in data series, deltas and statuses, and
  is never the only signal: deltas have an arrow and a sign, statuses an icon and a word.
- **Labels come from the catalog.** Metric and dimension names and descriptions come from the semantic catalog
  (`GET /api/v1/catalog`); the UI never writes its own definitions.
- **The URL is the state.** Site, range, comparison, filters, segment, metric and sort live in the URL, so every view
  can be shared and bookmarked.
- **Calm.** No motion the user did not cause; follow the system appearance, contrast and reduced-motion settings.

## Tokens and styling

- Use the semantic tokens through Tailwind (`bg-card`, `text-fg-muted`, `border-border`, `outline-ring`, …), never
  primitives. No `#hex`, `bg-white`, arbitrary values (`text-[…]`), `text-xs|sm|base` or `min-[…px]:` in
  `web/src/features/**`. Chart colours live in `web/src/lib/chart-theme.ts`.
- Shared pieces, never hand-rolled: `Switch`, `Textarea` (`input.tsx`), `Avatar`, `IconButton`, `Card clip` for a list or table frame, the `link` utility (or `Button variant="link"`) for text links, `refetching` plus `aria-busy` for a report that dims while it refetches. Controls disable at 50 % opacity.
  Also shared: `ConfirmDialog` (`confirm-dialog.tsx`), `RelTime` (`rel-time.tsx`), `SwitchRow` (`switch.tsx`),
  `CheckRow` (`input.tsx`), `CopyButton` (`code-block.tsx`) and, in `lib/`, `copyText`/`useCopy` (`clipboard.ts`),
  `useDebounced` (`use-debounced.ts`), `formatDate` (`format.ts`, account and organization timestamps in the
  viewer's zone) and `carrySiteSearch` (`search-params.ts`, typed search for links between site pages; no `as never`).
  A delete that can't be undone passes `typed` to `ConfirmDialog` (the user types the name).
  Report figures: a delta goes through `useComparability` (`features/report/use-comparability.ts`, the one
  first-event and coverage check; `comparabilityFrom` in `lib/compare.ts` when the daily figures are already loaded)
  plus `computeDelta`, never a coverage query of its own. Editor previews ("would have matched") use `PreviewBox`
  (`components/ui/preview-box.tsx`: counting, named error with retry). Sidebar figures use `useNavTotal`
  (`features/report/use-nav-total.ts`), which keeps page modules and the chart out of the shell.
- Motion: exits run on `data-[state=closed]` with `--ease-out` at 0.75 × the enter duration; menus, popovers and selects scale from their anchor; the ⌘K palette and repeat tooltips do not animate; skeletons are static.
- Mix colours in `oklab`, never `oklch` (hue interpolation turns red plus grey into violet).
- No sparkle icons; use `Bot` for AI assistants.
- Status borders and banners use the static `--danger-border`, `--warning-border`, `--success-border`,
  `--info-border` tokens. Status badges only when a state differs from the norm; success shows nothing.

## Numbers, dates and text

- **Every number on screen goes through `web/src/lib/format.ts`** (`formatCount`, `formatPercent`, `formatMoney`,
  `formatDuration`, `formatDay`, …). `new Intl.NumberFormat` anywhere else fails the design-rules test.
- Missing values render as `–` (with a screen-reader reason), never `0`, `NaN` or an empty cell. A measured zero is
  `0`; a module with no objects says "None yet".
- Dates are in the time zone of the website or app.
- Wording: the product is "adnek", always lower case. Tracked properties are a "website" or an "app", together
  "websites and apps"; UI text never says "site" (code, API fields and routes keep their technical names). Other
  analytics products are named only on [the compatibility page](../tracking/compatibility.md).
- **Every user-visible string goes through `t()`** from `web/src/lib/i18n` (English text as key; `de.ts` is typed
  against `en.ts`, so a missing German entry fails `tsc`). Use `t('{count} visits', { count })` for plurals and
  `tr()` for sentences that contain links or markup; never build a sentence from fragments. No raw text in JSX
  outside `code`/`kbd`, and no literal words in `aria-label`, `title`, `placeholder`, `alt`, `helper` or settings
  facts.
- Placeholders start with "e.g." and never replace a visible label.

## Layout

- Every page has one container (`<Page>`, `components/layout/page.tsx`): reports are fluid, settings and other
  `wide` pages are centred at 72rem. Nothing renders outside its container.
- **Card grids** (`CardGrid`, `Stack` in `components/ui/card-grid.tsx`): 12 columns, gap 16, and only the layouts
  `12`, `8-4`, `4-8`, `6-6`, `4-4-4`. The column count divides the number of cards in the row (three cards are
  `4-4-4`), so a row never ends with an empty cell. Cards in a row have equal heights; footers are pinned to the
  bottom. Responsive collapse follows the container width, never viewport media queries; when JS has to switch the
  layout (DataTable's list rows, a docked sheet), measure the element with `useMinWidth` (`lib/media.ts`).
  DataTable declares `@container/table`: a column hides with `@max-3xl/table:hidden` (`@max-5xl`, `@max-7xl` for
  the old `lg`, `xl`), never `max-md:hidden`, so a table in a narrow card drops columns as on a phone; page layouts
  use `@container/page` variants. Only page toolbars read the viewport (`useMediaQuery`); `design-rules.test.ts`
  checks both.
- **Settings panes** use the templates in `components/settings/page.tsx`: `SettingsOverview` (overview),
  `FormPage` with an optional `Aside` (form), `CollectionPage` (tables), `LongFormPage` with `SectionNav` (four or
  more sections). In two-column templates nothing spans both columns. A dirty pane saves only through the shared
  SaveBar (`components/settings/save-bar.tsx`); its form state comes from `useSavedForm` (`saved-form.ts`), never
  from an effect that copies refetched data over the fields. Also in `components/settings`: `useEditorSheet` and
  `EditorFooter` (create/edit sheet next to a list), `usePaneAction` (`?action=` from ⌘K), `useRowFocus` (focus
  after a row's dialog; rows carry `data-row-id`), `SkeletonRows` and `TwoStep` (`page.tsx`).
- Create actions sit in the head row, trailing, with one label pattern ("New goal", "Add website", "Invite people");
  card headers never carry a primary action.
- Empty and error states use `EmptyState` (`components/ui/empty-state.tsx`); error copy names the object ("This map
  couldn't load."), never exception text.
- One style per state: the current navigation row gets the ink tick (`current-tick`), selection a fill or underline,
  hover a `--muted` fill.

## Accessibility (WCAG 2.2 AA)

- Everything is reachable by keyboard; composite widgets use arrow keys with roving tabindex. Focus is always
  visible and never hidden under the sticky bar.
- Targets are at least 28 px on fine pointers and 44 px on touch.
- Keyboard hints ("⌘S saves", "Ctrl K") hide on coarse pointers (`pointer-coarse:hidden`).
- Text contrast is at least 4.5:1, control boundaries and chart series at least 3:1, in light and dark themes.
- Use `aria-current` for the current page, `aria-pressed`/`aria-selected` for toggles and tabs, `role="alert"` for
  errors. A focused chart moves its crosshair with the arrow keys and announces the values.
- Password fields never carry `autocomplete="off"` (browsers ignore it and it breaks password managers).
- The acceptance suite runs axe on key pages (no serious or critical violations): `e2e/tests/security.spec.ts`.

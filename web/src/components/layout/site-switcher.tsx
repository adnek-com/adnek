import { useQuery } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import { Command } from 'cmdk'
import { Check, ChevronsUpDown, Code2, LayoutGrid, Plus } from 'lucide-react'
import { useState } from 'react'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { toast } from '@/components/ui/toast'
import { useCan, useCurrentOrg } from '@/features/iam/api'
import { canGroup, NewGroupDialog, siteCaption } from '@/features/sites/group'
import { api, type Site, toRecords, unwrap, useSites } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { ymd } from '@/lib/dates'
import { kindIcon, scopeLabel, trackedSites } from '@/lib/features'
import { formatCount, formatDayRange } from '@/lib/format'
import { t } from '@/lib/i18n'
import { resolvePeriod, type SiteSearch, validateSiteSearch } from '@/lib/search-params'
import { cn } from '@/lib/utils'

/**
 * §5.11 switcher (pop-up button): search, websites, apps and groups, All websites and apps, Add website,
 * Add app, New group. Switching keeps the area, range and comparison, drops item-specific filters and offers Undo.
 */
export function SiteSwitcher({
  sites,
  current,
  className,
}: {
  sites: Site[]
  current?: Site
  /** The trigger's width limits where it sits (the ledger lets it grow past its column). */
  className?: string
}) {
  const [open, setOpen] = useState(false)
  const [newGroup, setNewGroup] = useState(false)
  // All websites and apps (the automatic group) has its own entry below the list, not a row in it.
  const all = trackedSites(sites).length >= 2 ? sites.find((s) => s.all) : undefined
  const listed = sites.filter((s) => !s.all)
  const navigate = useNavigate()
  const location = useRouterState({ select: (s) => s.location })
  const org = useCurrentOrg()
  // Add website, Add app and New group only for people who may add them.
  const canCreate = useCan('sites:create')
  // v3 §3: on All websites and apps / Add website or app the head names the organization.
  const orgScope = /^\/sites(\/new)?\/?$/.test(location.pathname)
  // "Choose a website or app" only when there is none to name (an org without sites), never while loading.
  const loading = useSites().isPending && !current
  // No website or app yet: nothing to find, switch to or install; only the add actions.
  const none = !loading && listed.length === 0
  const KindIcon = !orgScope && current ? kindIcon(current) : undefined
  const head = orgScope
    ? (org?.name ?? scopeLabel(sites))
    : (current?.name ?? t('Choose a website or app'))
  // B16 (partial): visitors per site for the current range, via the `site` dimension; only while open.
  const tz = current?.timezone || 'UTC'
  const { period } = resolvePeriod(
    validateSiteSearch(location.search as Record<string, unknown>),
    ymd(new Date(), tz),
    current?.first_event_at ? ymd(new Date(current.first_event_at), tz) : undefined,
  )
  const perSite = useQuery({
    queryKey: keys.query(
      'site-menu',
      sites.map((s) => s.id),
      period,
      tz,
    ),
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/query', {
          body: {
            site_ids: sites.map((s) => s.id),
            timezone: tz,
            ...period,
            metrics: ['visitors'],
            dimensions: ['site'],
          },
        }),
      ),
    enabled: open && sites.length > 0,
    staleTime: 60_000,
  })
  const visitors = new Map(
    (perSite.data ? toRecords(perSite.data) : []).map((r) => [
      String(r.site),
      Number(r.visitors ?? 0),
    ]),
  )

  function switchTo(site: Site) {
    setOpen(false)
    if (site.id === current?.id) return
    const area = location.pathname.match(/^\/sites\/\d+\/([^/]+)/)?.[1]
    const { f, ...search }: SiteSearch = location.search
    const hadFilters = Boolean(f)
    const back = location.href
    const siteId = String(site.id)
    if (area) navigate({ to: '/sites/$siteId/$area', params: { siteId, area }, search })
    else navigate({ to: '/sites/$siteId', params: { siteId }, search })
    if (hadFilters) {
      toast({
        title: t('Switched to {name}', { name: site.name }),
        description: t('Filters were cleared because they belong to the previous website or app.'),
        action: { label: t('Undo'), onClick: () => navigate({ href: back }) },
      })
    }
  }

  return (
    <>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          // The accessible name starts with the visible text (WCAG 2.5.3).
          aria-label={
            loading && !orgScope
              ? t('Switch website or app')
              : t('{head}. Switch website or app', { head })
          }
          className={cn(
            'flex min-h-(--control-h) min-w-0 items-center gap-1.5 rounded-md px-2 text-left text-title2 text-fg hover:bg-muted data-[state=open]:bg-muted',
            className,
          )}
        >
          {loading && !orgScope ? (
            <span aria-hidden="true" className="inline-block h-4 w-24 rounded-sm bg-muted" />
          ) : (
            <>
              {KindIcon && (
                <KindIcon aria-hidden="true" className="size-4 shrink-0 text-fg-muted" />
              )}
              <span className="min-w-0 truncate">{head}</span>
            </>
          )}
          <ChevronsUpDown aria-hidden="true" className="size-3.5 shrink-0 text-fg-subtle" />
        </PopoverTrigger>
        <PopoverContent
          align="start"
          aria-label={t('Switch website or app')}
          className="material w-80 p-1"
        >
          <Command label={t('Switch website or app')} className="flex flex-col">
            {listed.length >= 5 && (
              <Command.Input
                placeholder={t('Find a website or app…')}
                className="mb-1 min-h-(--control-h) w-full rounded-md bg-transparent px-2 text-body outline-none placeholder:text-fg-subtle"
              />
            )}
            {/* As tall as the window allows, so Add website, Add app and New group stay in view. */}
            <Command.List className="max-h-[calc(var(--radix-popover-content-available-height)-3.5rem)] overflow-y-auto">
              <Command.Empty className="px-2 py-3 text-callout text-fg-muted">
                {none ? t('No websites or apps yet') : t('No website or app matches')}
              </Command.Empty>
              {!none && (
                <Command.Group
                  heading={
                    listed.length > 1
                      ? t('Visitors, {range}', { range: formatDayRange(period.from, period.to) })
                      : undefined
                  }
                  className="[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-headline [&_[cmdk-group-heading]]:text-fg-subtle"
                >
                  {listed.map((s) => {
                    const Icon = kindIcon(s)
                    return (
                      <Command.Item
                        key={s.id}
                        value={`${s.name} ${s.domain}`}
                        onSelect={() => switchTo(s)}
                        className="flex min-h-(--row-h) cursor-pointer items-center gap-2 rounded-sm px-2 text-body data-[selected=true]:bg-selected"
                      >
                        <Icon aria-hidden="true" className="size-4 shrink-0 text-fg-muted" />
                        <span className="flex min-w-0 flex-1 flex-col leading-tight">
                          <span className="truncate">{s.name}</span>
                          <span className="truncate text-caption font-normal text-fg-muted">
                            {siteCaption(s)}
                          </span>
                        </span>
                        {visitors.has(String(s.id)) && (
                          <span className="text-callout text-fg-muted tabular-nums">
                            {formatCount(visitors.get(String(s.id)), 'kpi')}
                          </span>
                        )}
                        <Check
                          aria-label={
                            s.id === current?.id ? t('Current website or app') : undefined
                          }
                          aria-hidden={s.id === current?.id ? undefined : true}
                          className={s.id === current?.id ? 'size-4' : 'size-4 invisible'}
                        />
                      </Command.Item>
                    )
                  })}
                </Command.Group>
              )}
              {/* Nothing to add up for a person who reads one website or app. */}
              {trackedSites(sites).length >= 2 && (
                <Command.Item
                  value="All websites and apps"
                  onSelect={() => {
                    setOpen(false)
                    // A full report scope when the API lists the automatic group; else the list page.
                    if (all) switchTo(all)
                    else navigate({ to: '/sites' })
                  }}
                  className="mt-1 flex min-h-(--row-h) cursor-pointer items-center gap-2 rounded-sm border-t px-2 text-body data-[selected=true]:bg-selected"
                >
                  <LayoutGrid aria-hidden="true" className="size-4 text-fg-muted" />
                  <span className="min-w-0 flex-1 truncate">
                    {all
                      ? t('All websites and apps · {count}', { count: trackedSites(sites).length })
                      : t('Websites and apps · {count}', { count: trackedSites(sites).length })}
                  </span>
                  <Check
                    aria-label={
                      all && all.id === current?.id ? t('Current website or app') : undefined
                    }
                    aria-hidden={all && all.id === current?.id ? undefined : true}
                    className={all && all.id === current?.id ? 'size-4' : 'size-4 invisible'}
                  />
                </Command.Item>
              )}
              {!none && (
                <Command.Item
                  value="Tracking code"
                  onSelect={() => {
                    setOpen(false)
                    navigate({ to: '/settings/$pane', params: { pane: 'tracking' } })
                  }}
                  className="flex min-h-(--row-h) cursor-pointer items-center gap-2 rounded-sm px-2 text-body data-[selected=true]:bg-selected"
                >
                  <Code2 aria-hidden="true" className="size-4 text-fg-muted" />
                  {t('Tracking code')}
                </Command.Item>
              )}
              {canCreate && (
                <>
                  <Command.Item
                    value="Add website"
                    onSelect={() => {
                      setOpen(false)
                      navigate({ to: '/sites/new' })
                    }}
                    className="flex min-h-(--row-h) cursor-pointer items-center gap-2 rounded-sm px-2 text-body data-[selected=true]:bg-selected"
                  >
                    <Plus aria-hidden="true" className="size-4 text-fg-muted" />
                    {t('Add website…')}
                  </Command.Item>
                  <Command.Item
                    value="Add app"
                    onSelect={() => {
                      setOpen(false)
                      navigate({ to: '/sites/new', search: { kind: 'app' } })
                    }}
                    className="flex min-h-(--row-h) cursor-pointer items-center gap-2 rounded-sm px-2 text-body data-[selected=true]:bg-selected"
                  >
                    <Plus aria-hidden="true" className="size-4 text-fg-muted" />
                    {t('Add app…')}
                  </Command.Item>
                </>
              )}
              {canCreate && canGroup(sites) && (
                <Command.Item
                  value="New group"
                  onSelect={() => {
                    setOpen(false)
                    setNewGroup(true)
                  }}
                  className="flex min-h-(--row-h) cursor-pointer items-center gap-2 rounded-sm px-2 text-body data-[selected=true]:bg-selected"
                >
                  <Plus aria-hidden="true" className="size-4 text-fg-muted" />
                  {t('New group…')}
                </Command.Item>
              )}
            </Command.List>
          </Command>
        </PopoverContent>
      </Popover>
      <NewGroupDialog open={newGroup} onOpenChange={setNewGroup} />
    </>
  )
}

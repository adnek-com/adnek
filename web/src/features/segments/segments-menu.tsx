import { ChevronDown, Tag } from 'lucide-react'
import { useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button, buttonVariants } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuLabel,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
  MenuTrigger,
} from '@/components/ui/menu'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { toast } from '@/components/ui/toast'
import { errorText, useCan } from '@/features/iam/api'
import { ConfirmDialog } from '@/features/iam/common'
import { useSite } from '@/features/report/site-context'
import { dimensionName } from '@/lib/areas'
import { chipLabel, type FilterChip, serializeFilters } from '@/lib/filters'
import { dimensionValueLabel } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  activeSegment,
  type Segment,
  segmentNameError,
  useCreateSegment,
  useDeleteSegment,
  useSegments,
  useUpdateSegment,
} from './segments-api'

type DialogKind = 'save' | 'manage' | null

/** "Shared · All sites" — where a segment applies and who sees it. */
const scopeText = (s: Segment) =>
  s.visibility === 'org'
    ? t('Shared · {value}', { value: s.site_id === null ? 'All websites and apps' : 'This site' })
    : t('Only you · {value}', { value: s.site_id === null ? 'All websites and apps' : 'This site' })

/** The current chips as one line, for the save dialog. */
export function chipsSummary(chips: FilterChip[]): string {
  return chips
    .map((c) => {
      const l = chipLabel(c, dimensionName(c.dimension), (v) => dimensionValueLabel(c.dimension, v))
      return `${l.dimension} ${l.operator} ${l.values}`
    })
    .join('; ')
}

/**
 * design-system §5.5 Segments: apply a saved segment (it becomes the `f` param, so chips and share
 * links carry it), save the chips as a segment, manage segments. `variant="chip"` is the filter bar's
 * leftmost segment chip (only while a saved segment is applied).
 */
export function SegmentsMenu({ variant = 'toolbar' }: { variant?: 'toolbar' | 'chip' }) {
  const ctx = useSite()
  const segments = useSegments(ctx.site.id)
  const list = segments.data ?? []
  const active = activeSegment(list, ctx.chips)
  const [dialog, setDialog] = useState<DialogKind>(null)
  if (variant === 'chip' && !active) return null
  const trigger =
    variant === 'chip'
      ? cn(
          'inline-flex min-h-(--chip-h) max-w-full items-center gap-1.5 rounded-full border border-border-input bg-selected px-3 text-callout text-fg',
          'hover:bg-muted data-[state=open]:bg-muted',
        )
      : cn(buttonVariants({ variant: 'ghost' }), 'px-2 text-fg data-[state=open]:bg-muted')
  return (
    <>
      <Menu modal={false}>
        <MenuTrigger
          className={trigger}
          aria-label={
            variant === 'chip'
              ? t('Segment {name}, change segment', { name: active?.name })
              : undefined
          }
        >
          {variant === 'chip' ? (
            <>
              <Tag aria-hidden="true" className="size-3.5 shrink-0 fill-current text-fg-muted" />
              <span className="truncate font-medium">{active?.name}</span>
            </>
          ) : (
            t('Segments')
          )}
          <ChevronDown aria-hidden="true" className="size-3.5 text-fg-subtle" />
        </MenuTrigger>
        <MenuContent className="max-w-80">
          {segments.isError ? (
            <MenuItem disabled>{t('Segments unavailable')}</MenuItem>
          ) : list.length === 0 ? (
            <MenuItem disabled>
              {segments.isPending ? t('Loading…') : t('No saved segments')}
            </MenuItem>
          ) : (
            <>
              <MenuLabel>{t('Apply a segment')}</MenuLabel>
              <MenuRadioGroup
                value={active ? String(active.id) : ''}
                onValueChange={(v) => {
                  const s = list.find((x) => String(x.id) === v)
                  if (s) ctx.setSearch({ f: s.filter })
                }}
              >
                {list.map((s) => (
                  <MenuRadioItem key={s.id} value={String(s.id)}>
                    <span className="flex min-w-0 flex-col py-1">
                      <span className="truncate">{s.name}</span>
                      <span className="text-caption text-fg-subtle">{scopeText(s)}</span>
                    </span>
                  </MenuRadioItem>
                ))}
              </MenuRadioGroup>
            </>
          )}
          <MenuSeparator />
          <MenuItem disabled={!ctx.chips.length || !!active} onSelect={() => setDialog('save')}>
            {t('Save as segment…')}
          </MenuItem>
          <MenuItem disabled={!list.length} onSelect={() => setDialog('manage')}>
            {t('Manage segments…')}
          </MenuItem>
          {active && <MenuItem onSelect={() => ctx.setChips([])}>{t('Remove segment')}</MenuItem>}
        </MenuContent>
      </Menu>
      <SaveSegmentDialog
        open={dialog === 'save'}
        onOpenChange={(o) => setDialog(o ? 'save' : null)}
      />
      <ManageSegmentsDialog
        open={dialog === 'manage'}
        onOpenChange={(o) => setDialog(o ? 'manage' : null)}
        segments={list}
      />
    </>
  )
}

/** Filter bar button next to "Clear all" (§5.5: with 1+ chips, "Save as segment…"). */
export function SaveSegmentButton() {
  const ctx = useSite()
  const segments = useSegments(ctx.site.id)
  const [open, setOpen] = useState(false)
  if (!ctx.chips.length || activeSegment(segments.data, ctx.chips)) return null
  return (
    <>
      <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
        {t('Save as segment…')}
      </Button>
      <SaveSegmentDialog open={open} onOpenChange={setOpen} />
    </>
  )
}

export function SaveSegmentDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open && <SaveSegmentForm onDone={() => onOpenChange(false)} />}
    </Dialog>
  )
}

function SaveSegmentForm({ onDone }: { onDone: () => void }) {
  const ctx = useSite()
  const canShare = useCan('segments:write')
  const create = useCreateSegment()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [scope, setScope] = useState<'site' | 'all'>('site')
  const [visibility, setVisibility] = useState<'private' | 'org'>('private')
  const [touched, setTouched] = useState(false)
  const nameError = touched ? segmentNameError(name) : undefined
  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (segmentNameError(name)) return
    try {
      const s = await create.mutateAsync({
        site_id: ctx.site.id,
        all_sites: scope === 'all',
        name: name.trim(),
        description: description.trim(),
        filter: serializeFilters(ctx.chips),
        visibility,
      })
      toast({ title: t('Segment “{name}” saved', { name: s.name }), tone: 'success' })
      onDone()
    } catch {
      // shown in the banner below
    }
  }
  return (
    <DialogContent>
      <DialogHeader>
        <DialogTitle>{t('Save as segment')}</DialogTitle>
        <DialogDescription>{chipsSummary(ctx.chips)}</DialogDescription>
      </DialogHeader>
      <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
        <Field label={t('Name')} error={nameError}>
          <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoFocus />
        </Field>
        <Field label={t('Description')} helper={t('Optional.')}>
          <Input
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            maxLength={500}
          />
        </Field>
        <div className="flex flex-col gap-1.5">
          <span className="text-headline text-fg">{t('Applies to')}</span>
          <SegmentedControl
            label={t('Applies to')}
            value={scope}
            onValueChange={setScope}
            options={[
              { value: 'site', label: ctx.site.name },
              { value: 'all', label: t('All websites and apps') },
            ]}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <span className="text-headline text-fg">{t('Visible to')}</span>
          <SegmentedControl
            label={t('Visible to')}
            value={visibility}
            onValueChange={setVisibility}
            options={[
              { value: 'private', label: t('Only me') },
              { value: 'org', label: t('Organization') },
            ]}
          />
          {visibility === 'org' && !canShare && (
            <p className="text-callout text-fg-muted">
              {t('Sharing needs the segments:write permission; saving may be refused.')}
            </p>
          )}
        </div>
        <p className="text-callout text-fg-muted">
          {t('Segments filter at query time, so they apply to all past data too.')}
        </p>
        {create.isError && <Banner tone="danger">{errorText(create.error)}</Banner>}
        <DialogFooter>
          <Button type="button" onClick={onDone}>
            {t('Cancel')}
          </Button>
          <Button type="submit" variant="primary" loading={create.isPending}>
            {t('Save segment')}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  )
}

/** Rename, share/unshare and delete; rows you cannot change are listed read-only. */
export function ManageSegmentsDialog({
  open,
  onOpenChange,
  segments,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  segments: Segment[]
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t('Segments')}</DialogTitle>
        </DialogHeader>
        <ul className="flex flex-col divide-y">
          {segments.map((s) => (
            <SegmentRow key={s.id} segment={s} />
          ))}
        </ul>
        {segments.length === 0 && (
          <p className="text-callout text-fg-muted">{t('No saved segments.')}</p>
        )}
        <DialogFooter>
          <Button onClick={() => onOpenChange(false)}>{t('Done')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function SegmentRow({ segment: s }: { segment: Segment }) {
  const update = useUpdateSegment()
  const del = useDeleteSegment()
  const canShare = useCan('segments:write')
  const [renaming, setRenaming] = useState(false)
  const [name, setName] = useState(s.name)
  const [confirm, setConfirm] = useState(false)
  const nameError = renaming ? segmentNameError(name) : undefined
  async function rename(e: React.FormEvent) {
    e.preventDefault()
    if (nameError) return
    try {
      await update.mutateAsync({ id: s.id, name: name.trim() })
      setRenaming(false)
    } catch {
      // banner
    }
  }
  return (
    <li className="flex flex-col gap-2 py-3">
      {renaming ? (
        <form onSubmit={rename} className="flex items-start gap-2">
          <Field label={t('Name')} error={nameError} className="flex-1">
            <Input value={name} onChange={(e) => setName(e.target.value)} autoFocus />
          </Field>
          <div className="mt-6.5 flex gap-2">
            <Button
              type="button"
              onClick={() => {
                setName(s.name)
                setRenaming(false)
              }}
            >
              {t('Cancel')}
            </Button>
            <Button type="submit" variant="primary" loading={update.isPending}>
              {t('Save')}
            </Button>
          </div>
        </form>
      ) : (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <div className="flex min-w-0 flex-1 flex-col">
            <span className="truncate text-body font-medium text-fg">{s.name}</span>
            <span className="text-caption text-fg-subtle">
              {scopeText(s)}
              {s.description ? ` · ${s.description}` : ''}
            </span>
          </div>
          {s.editable && (
            <div className="flex items-center gap-1">
              {(s.visibility === 'org' || canShare) && (
                <label className="flex min-h-(--control-h) items-center gap-2 px-2 text-callout text-fg">
                  <input
                    type="checkbox"
                    role="switch"
                    aria-checked={s.visibility === 'org'}
                    aria-label={t('Share {name} with the organization', { name: s.name })}
                    checked={s.visibility === 'org'}
                    disabled={update.isPending}
                    onChange={(e) =>
                      update.mutate({ id: s.id, visibility: e.target.checked ? 'org' : 'private' })
                    }
                    className="size-4 accent-(--primary)"
                  />
                  {t('Shared')}
                </label>
              )}
              <Button
                variant="ghost"
                size="sm"
                aria-label={t('Rename {name}', { name: s.name })}
                onClick={() => setRenaming(true)}
              >
                {t('Rename')}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                aria-label={t('Delete {name}', { name: s.name })}
                onClick={() => setConfirm(true)}
              >
                {t('Delete')}
              </Button>
            </div>
          )}
        </div>
      )}
      {update.isError && <Banner tone="danger">{errorText(update.error)}</Banner>}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t('Delete segment “{name}”?', { name: s.name })}
        description={
          s.visibility === 'org'
            ? t(
                'It is removed for everyone in the organization. Links with its filter keep working.',
              )
            : t('Links with its filter keep working.')
        }
        confirm={t('Delete segment')}
        onConfirm={() => del.mutateAsync(s.id)}
      />
    </li>
  )
}

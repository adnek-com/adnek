import { Copy, EyeOff, Link2, MoreHorizontal } from 'lucide-react'
import { type FormEvent, useId, useState } from 'react'
import { Button, IconButton } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { errorText, useCan } from '@/features/iam/api'
import { useSite } from '@/features/report/site-context'
import { copyText } from '@/lib/clipboard'
import { isAppSite } from '@/lib/features'
import { t } from '@/lib/i18n'
import {
  type ExceptionGroup,
  errorMarkdown,
  ignoreUntil,
  type StateChange,
  useSetErrorState,
} from './errors-api'

type Opened = 'resolve' | 'ignore' | undefined

/**
 * Head-row actions: Copy as Markdown; Resolve… and Ignore… or Reopen with annotations:write. Phones keep one
 * action (Resolve… or Reopen) and put Share, Copy as Markdown and Ignore… into a ⋯ menu.
 */
export function GroupActions({ g, wide }: { g: ExceptionGroup; wide: boolean }) {
  const { site, timezone } = useSite()
  const app = isAppSite(site)
  const canTriage = useCan('annotations:write')
  const set = useSetErrorState(site.id, g.fingerprint)
  const [open, setOpen] = useState<Opened>()
  const closed = g.state === 'resolved' || g.state === 'ignored'
  const copyMarkdown = () =>
    void copyText(errorMarkdown(g, window.location.href, timezone, app), t('Markdown'))
  const ignore = canTriage && !closed
  // A failed attempt's error belongs to that attempt: closing or reopening the dialog clears it.
  const show = (m: Opened) => {
    set.reset()
    setOpen(m)
  }
  const primary =
    canTriage &&
    (closed ? (
      <Button
        loading={set.isPending}
        onClick={() =>
          set.mutate(
            { state: 'open' },
            {
              onSuccess: () =>
                toast({
                  title: app ? t('Crash group reopened') : t('Error group reopened'),
                  tone: 'success',
                }),
              onError: (e) =>
                toast({
                  title: t('Couldn’t reopen'),
                  description: errorText(e),
                  tone: 'error',
                }),
            },
          )
        }
      >
        {t('Reopen')}
      </Button>
    ) : (
      <Button variant="primary" aria-haspopup="dialog" onClick={() => show('resolve')}>
        {t('Resolve…')}
      </Button>
    ))
  return (
    <>
      {wide ? (
        <>
          <Button variant="ghost" onClick={copyMarkdown}>
            <Copy aria-hidden="true" />
            {t('Copy as Markdown')}
          </Button>
          {ignore && (
            <Button aria-haspopup="dialog" onClick={() => show('ignore')}>
              {t('Ignore…')}
            </Button>
          )}
          {primary}
        </>
      ) : (
        <>
          {primary}
          <Menu modal={false}>
            <MenuTrigger asChild>
              <IconButton label={t('More actions')} variant="ghost">
                <MoreHorizontal aria-hidden="true" />
              </IconButton>
            </MenuTrigger>
            <MenuContent align="start">
              <MenuItem onSelect={() => void copyText(window.location.href, t('Link'))}>
                <Link2 aria-hidden="true" />
                {t('Copy link')}
              </MenuItem>
              <MenuItem onSelect={copyMarkdown}>
                <Copy aria-hidden="true" />
                {t('Copy as Markdown')}
              </MenuItem>
              {ignore && (
                <MenuItem onSelect={() => show('ignore')}>
                  <EyeOff aria-hidden="true" />
                  {t('Ignore…')}
                </MenuItem>
              )}
            </MenuContent>
          </Menu>
        </>
      )}
      {open && (
        <StateDialog
          app={app}
          mode={open}
          g={g}
          onClose={() => show(undefined)}
          onSubmit={(body, done) =>
            set.mutate(body, {
              onSuccess: () => {
                toast({ title: done, tone: 'success' })
                setOpen(undefined)
              },
            })
          }
          pending={set.isPending}
          error={set.error ? errorText(set.error) : undefined}
        />
      )}
    </>
  )
}

type IgnoreMode = 'forever' | 'time' | 'count'

/** The API's limit for ignore_count. */
const MAX_IGNORE_COUNT = 1_000_000

/** Resolve (optionally in a release) or ignore (forever, for a time, until n more events). */
function StateDialog({
  app,
  mode,
  g,
  onClose,
  onSubmit,
  pending,
  error,
}: {
  app: boolean
  mode: 'resolve' | 'ignore'
  g: ExceptionGroup
  onClose: () => void
  onSubmit: (body: StateChange, done: string) => void
  pending: boolean
  error?: string
}) {
  const id = useId()
  const [release, setRelease] = useState('')
  const [how, setHow] = useState<IgnoreMode>('forever')
  const [days, setDays] = useState('7')
  const [more, setMore] = useState('100')
  const [tried, setTried] = useState(false)
  const n = Number(more)
  const moreError =
    how === 'count' && !(Number.isInteger(n) && n >= 1 && n <= MAX_IGNORE_COUNT)
      ? t('Enter a whole number from 1 to {max}.', { max: MAX_IGNORE_COUNT })
      : undefined

  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (mode === 'resolve') {
      const r = release.trim()
      onSubmit(
        { state: 'resolved', ...(r ? { resolved_in_release: r } : {}) },
        r
          ? t('Resolved in {release}', { release: r })
          : app
            ? t('Crash group resolved')
            : t('Error group resolved'),
      )
      return
    }
    if (moreError) return
    onSubmit(
      {
        state: 'ignored',
        ...(how === 'time' ? { ignored_until: ignoreUntil(Number(days)) } : {}),
        ...(how === 'count' ? { ignore_count: Number(more) } : {}),
      },
      app ? t('Crash group ignored') : t('Error group ignored'),
    )
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md">
        <form onSubmit={submit} noValidate className="flex flex-col gap-5">
          <DialogHeader>
            <DialogTitle>
              {mode === 'resolve'
                ? t('Resolve “{type}”?', { type: g.type })
                : t('Ignore “{type}”?', { type: g.type })}
            </DialogTitle>
            <DialogDescription>
              {mode === 'resolve'
                ? t(
                    'If it happens again, the group shows as regressed and can alert. With a release, only events from a later release count.',
                  )
                : t(
                    'Ignored groups still count in the figures, but leave the default list and never alert.',
                  )}
            </DialogDescription>
          </DialogHeader>
          {error && (
            <p role="alert" className="text-callout text-danger">
              {error}
            </p>
          )}
          {mode === 'resolve' ? (
            <Field
              label={t('In release')}
              helper={t('Optional. The release that contains the fix.')}
            >
              <Input
                value={release}
                maxLength={64}
                autoComplete="off"
                spellCheck={false}
                autoFocus
                placeholder={
                  g.last_release ? t('e.g. {example}', { example: g.last_release }) : undefined
                }
                className="font-mono"
                onChange={(e) => setRelease(e.target.value)}
              />
            </Field>
          ) : (
            <div className="flex flex-col gap-3">
              <SegmentedControl<IgnoreMode>
                label={t('Ignore')}
                value={how}
                onValueChange={setHow}
                options={[
                  { value: 'forever', label: t('Forever') },
                  { value: 'time', label: t('For a time') },
                  { value: 'count', label: t('After more events') },
                ]}
                className="self-start"
              />
              {how === 'time' && (
                <Field label={t('For')}>
                  <Select
                    id={`${id}-days`}
                    value={days}
                    onValueChange={setDays}
                    options={[1, 7, 30, 90].map((d) => ({
                      value: String(d),
                      label: t('{count} days', { count: d }),
                    }))}
                  />
                </Field>
              )}
              {how === 'count' && (
                <Field
                  label={t('More events')}
                  helper={t('The group opens again after this many more events.')}
                  error={tried ? moreError : undefined}
                >
                  <Input
                    value={more}
                    inputMode="numeric"
                    autoComplete="off"
                    className="tabular-nums"
                    onChange={(e) => setMore(e.target.value)}
                  />
                </Field>
              )}
            </div>
          )}
          <DialogFooter>
            <Button type="button" onClick={onClose}>
              {t('Cancel')}
            </Button>
            <Button type="submit" variant="primary" loading={pending}>
              {mode === 'resolve' ? t('Resolve') : t('Ignore')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

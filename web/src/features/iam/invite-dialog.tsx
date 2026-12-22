import { useQueryClient } from '@tanstack/react-query'
import { Check, X } from 'lucide-react'
import { type FormEvent, useId, useRef, useState } from 'react'
import { ShowOnce } from '@/components/settings/show-once'
import { Banner } from '@/components/ui/banner'
import { Button, IconButton } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { CheckRow, Label } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { SwitchRow } from '@/components/ui/switch'
import { siteCaption } from '@/features/sites/group'
import { useSites } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { createInvitation, errorText, type MeOrg, type OrgRole, useRoles } from './api'
import { VISITOR_DATA_ROLES } from './org-common'
import { RoleSelect } from './role-picker'

// ── Invite people (settings.md §5.4) ─────────────────────────────────────────────────────────

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/
const MAX_INVITES = 20
/** Org roles offered when inviting; "Member" is 'Choose websites and apps' with a per-site role. */
const INVITE_ROLES = ['owner', 'admin', 'analyst', 'viewer', 'billing'] as const
/** The site role a chosen-sites invitation grants for each org role. */
const SITE_GRANT_ROLE: Record<string, string> = {
  admin: 'site_admin',
  analyst: 'analyst',
  viewer: 'viewer',
}

/** Paste and typing split on whitespace, commas and semicolons. */
export const splitEmails = (text: string) =>
  text
    .split(/[\s,;]+/)
    .map((s) => s.trim())
    .filter(Boolean)

export function emailsError(list: string[]): string | undefined {
  const invalid = list.filter((e) => !EMAIL.test(e))
  if (list.length === 0) return t('Enter at least one email address.')
  if (invalid.length) return t('Check {invalid}.', { invalid: invalid.join(', ') })
  if (list.length > MAX_INVITES)
    return t('Invite at most {MAX_INVITES} people at once.', { MAX_INVITES })
  return undefined
}

interface InviteResult {
  email: string
  id?: number
  url?: string
  error?: string
}

export function InviteDialog({
  org,
  onClose,
  onCloseAutoFocus,
}: {
  org: MeOrg
  /** `sent`: invitations created; `firstId`: the first new invitation (its row gets focus). */
  onClose: (sent: number, firstId?: number) => void
  onCloseAutoFocus?: (e: Event) => void
}) {
  const qc = useQueryClient()
  const roles = useRoles()
  const sites = useSites()
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === org.id && !s.all)
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [emails, setEmails] = useState<string[]>([])
  const [draft, setDraft] = useState('')
  const [role, setRole] = useState('viewer')
  const [scope, setScope] = useState<'all' | 'some'>('all')
  const [siteIds, setSiteIds] = useState<number[]>([])
  const [visitorData, setVisitorData] = useState(false)
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [results, setResults] = useState<InviteResult[]>()

  const perSite = role in SITE_GRANT_ROLE
  const limit = perSite && scope === 'some'
  const emailError = emailsError(emails)
  const sitesError =
    limit && siteIds.length === 0 ? t('Choose at least one website or app.') : undefined
  const add = (text: string) => {
    const parts = splitEmails(text)
    if (parts.length) setEmails((l) => [...new Set([...l, ...parts])])
  }
  const remove = (e: string) => {
    setEmails((l) => l.filter((x) => x !== e))
    input.current?.focus()
  }
  const created = (results ?? []).filter((r) => r.id !== undefined)
  const done = () => onClose(created.length, created[0]?.id)
  const [only] = results ?? []
  const singleLink = results?.length === 1 && only?.url ? only : undefined

  async function submit(e: FormEvent) {
    e.preventDefault()
    const list = [...new Set([...emails, ...splitEmails(draft)])]
    setEmails(list)
    setDraft('')
    setTried(true)
    if (emailsError(list)) {
      input.current?.focus()
      return
    }
    if (sitesError) return
    setBusy(true)
    const out: InviteResult[] = []
    for (const email of list) {
      try {
        const res = await createInvitation(org.id, {
          email,
          role: (limit ? 'member' : role) as OrgRole,
          visitor_data: !limit && VISITOR_DATA_ROLES.includes(role) ? visitorData : undefined,
          site_grants: limit
            ? siteIds.map((s) => ({
                site_id: s,
                role: SITE_GRANT_ROLE[role] ?? 'viewer',
                visitor_data: role !== 'admin' && visitorData,
              }))
            : undefined,
        })
        out.push({ email, id: res.invitation.id, url: res.invite_url })
      } catch (err) {
        out.push({ email, error: errorText(err) })
      }
    }
    setBusy(false)
    await qc.invalidateQueries({ queryKey: keys.org(org.id, 'invitations') })
    setResults(out)
  }

  const errorId = `${id}-emails-err`
  return (
    // A single copied link is a show-once secret: only its Done closes the dialog.
    <Dialog open onOpenChange={(o) => !o && !singleLink && done()}>
      <DialogContent
        size="md"
        fullScreen
        hideClose={!!singleLink}
        onCloseAutoFocus={onCloseAutoFocus}
      >
        {singleLink ? (
          <ShowOnce
            secret={singleLink.url ?? ''}
            title={t('Invitation ready')}
            what={t('invite link')}
            step={2}
            stepCount={2}
            description={t(
              'This server doesn’t send email. Send this link to {email} yourself; it expires in 7 days.',
              { email: singleLink.email },
            )}
            warning={t(
              'This is the only time the invite link is shown. Accepting a copied link doesn’t confirm the person’s email address.',
            )}
            onDone={done}
          />
        ) : results ? (
          <>
            <DialogHeader step={2} stepCount={2} stepName={t('Send the invitations')}>
              <DialogTitle>{t('Invitations ready')}</DialogTitle>
              <DialogDescription>
                {results.some((r) => r.url)
                  ? t(
                      'This server doesn’t send email: pass each link on yourself. Links expire in 7 days.',
                    )
                  : t('They get an email and have 7 days to accept.')}
              </DialogDescription>
            </DialogHeader>
            <ul className="flex flex-col">
              {results.map((r) => (
                <li key={r.email} className="flex flex-col gap-1 border-t py-2 first:border-t-0">
                  <span className="flex flex-wrap items-center justify-between gap-2">
                    <span className="min-w-0 truncate text-body font-medium text-fg">
                      {r.email}
                    </span>
                    {r.error ? (
                      <span className="inline-flex items-center gap-1 text-callout text-danger">
                        <X aria-hidden="true" className="size-3.5" />
                        {t('Not invited')}
                      </span>
                    ) : r.url ? null : (
                      <span className="inline-flex items-center gap-1 text-callout text-success">
                        <Check aria-hidden="true" className="size-3.5" />
                        {t('Sent')}
                      </span>
                    )}
                  </span>
                  {r.error && <span className="text-callout text-fg-muted">{r.error}</span>}
                  {r.url && (
                    <CodeBlock
                      code={r.url}
                      label={t('Copy link for {email}', { email: r.email })}
                    />
                  )}
                </li>
              ))}
            </ul>
            {results.some((r) => r.url) && (
              <Banner tone="warning">
                {t(
                  'These links are shown only now. Accepting a copied link doesn’t confirm the person’s email address.',
                )}
              </Banner>
            )}
            <DialogFooter>
              <Button variant="primary" autoFocus onClick={done}>
                {t('Done')}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <form onSubmit={submit} noValidate className="flex flex-col gap-5">
            <DialogHeader step={1} stepCount={2} stepName={t('Who and what role')}>
              <DialogTitle>{t('Invite people to {name}', { name: org.name })}</DialogTitle>
              <DialogDescription>{t('They get access once they accept.')}</DialogDescription>
            </DialogHeader>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${id}-emails`}>{t('Email addresses')}</Label>
              <div
                className={cn(
                  'flex min-h-(--control-h) flex-wrap items-center gap-1.5 rounded-md border border-border-input bg-card px-2 py-1 focus-within:border-ring',
                  tried && emailError && 'border-danger',
                )}
              >
                {emails.length > 0 && (
                  <ul aria-label={t('Addresses to invite')} className="contents">
                    {emails.map((e) => {
                      const bad = !EMAIL.test(e)
                      return (
                        <li
                          key={e}
                          className={cn(
                            'inline-flex max-w-full items-center gap-1 rounded-sm bg-muted py-0.5 pr-0.5 pl-2 text-callout text-fg',
                            bad && 'bg-danger-subtle text-danger',
                          )}
                        >
                          <span className="truncate">{e}</span>
                          {bad && <span className="sr-only"> {t('(not an email address)')}</span>}
                          <IconButton
                            label={t('Remove {name}', { name: e })}
                            tooltip={false}
                            size="icon-xs"
                            onClick={() => remove(e)}
                          >
                            <X aria-hidden="true" className="size-3" />
                          </IconButton>
                        </li>
                      )
                    })}
                  </ul>
                )}
                <input
                  ref={input}
                  id={`${id}-emails`}
                  type="email"
                  multiple
                  value={draft}
                  autoComplete="off"
                  spellCheck={false}
                  autoFocus
                  aria-invalid={tried && emailError ? true : undefined}
                  aria-describedby={tried && emailError ? errorId : `${id}-emails-help`}
                  onChange={(e) => {
                    const v = e.target.value
                    if (/[\s,;]/.test(v)) {
                      add(v)
                      setDraft('')
                    } else setDraft(v)
                  }}
                  onPaste={(e) => {
                    e.preventDefault()
                    add(`${draft} ${e.clipboardData.getData('text')}`)
                    setDraft('')
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && draft.trim()) {
                      e.preventDefault()
                      add(draft)
                      setDraft('')
                    } else if (e.key === 'Backspace' && !draft && emails.length) {
                      setEmails((l) => l.slice(0, -1))
                    }
                  }}
                  onBlur={() => {
                    add(draft)
                    setDraft('')
                  }}
                  className="min-h-8 min-w-40 flex-1 bg-transparent text-body text-fg outline-none"
                />
              </div>
              {tried && emailError ? (
                <p id={errorId} role="alert" className="text-callout text-danger">
                  {emailError}
                </p>
              ) : (
                <p id={`${id}-emails-help`} className="text-callout text-fg-muted">
                  {t('Paste a list or separate with commas. Up to {MAX_INVITES} at once.', {
                    MAX_INVITES,
                  })}
                </p>
              )}
            </div>
            <RoleSelect
              roles={roles.data}
              options={INVITE_ROLES}
              value={role}
              onChange={(r) => {
                setRole(r)
                if (!(r in SITE_GRANT_ROLE)) setScope('all')
              }}
              actorPerms={org.permissions}
            />
            {perSite && (
              <fieldset
                className="flex flex-col gap-2"
                aria-describedby={tried && sitesError ? `${id}-sites-err` : undefined}
              >
                <legend className="mb-2 text-headline text-fg">{t('Websites and apps')}</legend>
                <SegmentedControl
                  label={t('Websites and apps')}
                  className="self-start"
                  value={scope}
                  onValueChange={setScope}
                  options={[
                    { value: 'all', label: t('All websites and apps') },
                    { value: 'some', label: t('Choose websites and apps') },
                  ]}
                />
                {scope === 'some' && (
                  <div>
                    {orgSites.length === 0 && (
                      <p className="text-callout text-fg-muted">
                        {t('This organization has no websites or apps yet.')}
                      </p>
                    )}
                    {orgSites.map((s) => (
                      <CheckRow
                        key={s.id}
                        id={`${id}-site-${s.id}`}
                        label={s.name}
                        description={siteCaption(s)}
                        checked={siteIds.includes(s.id)}
                        onChange={(on) =>
                          setSiteIds((l) => (on ? [...l, s.id] : l.filter((x) => x !== s.id)))
                        }
                      />
                    ))}
                    {tried && sitesError && (
                      <p id={`${id}-sites-err`} role="alert" className="text-callout text-danger">
                        {sitesError}
                      </p>
                    )}
                  </div>
                )}
              </fieldset>
            )}
            {VISITOR_DATA_ROLES.includes(role) && (
              <SwitchRow
                bare
                id={`${id}-vd`}
                label={t('Visitor-level data')}
                description={t('Also see the visits log and visitor profiles. Off by default.')}
                checked={visitorData}
                onChange={setVisitorData}
              />
            )}
            <DialogFooter>
              <Button onClick={() => onClose(0)}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {emails.length > 1
                  ? t('Invite {length} people', { length: emails.length })
                  : t('Invite')}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}

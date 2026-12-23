import { useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Check } from 'lucide-react'
import { useId, useState } from 'react'
import {
  Aside,
  FactList,
  FormPage,
  Group,
  NoAccess,
  Row,
  SkeletonRows,
  TwoStep,
} from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Avatar, initials } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { keys } from '@/lib/api/keys'
import { formatDate } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { localeSettings, setStoredUiLanguage, UI_LANGUAGES, type UiLanguage } from '@/lib/locale'
import { cn } from '@/lib/utils'
import {
  errorText,
  type Me,
  type MeUser,
  roleLabel,
  setCurrentOrg,
  useCurrentOrg,
  useSetupStatus,
} from './api'
import { useRequestEmailVerification, useUpdateProfile } from './mutations'
import { methodLabel, SIGN_IN, twoStepOn, useSessionUser } from './you-common'

// ── Profile (T2) ─────────────────────────────────────────────────────────────────────────────

export function ProfilePane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <FormPage title={t('Profile')}>
        <Card clip>
          <SkeletonRows />
        </Card>
      </FormPage>
    )
  if (!ok || !me?.user)
    return (
      <FormPage title={t('Profile')}>
        <NoAccess pane={t('Profile')} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <ProfileForm me={me} />
}

const languageName = (l: string) => new Intl.DisplayNames([l], { type: 'language' }).of(l) ?? l

function ProfileForm({ me }: { me: Me }) {
  const qc = useQueryClient()
  const updateProfile = useUpdateProfile()
  const requestEmailVerification = useRequestEmailVerification()
  const setup = useSetupStatus()
  const current = useCurrentOrg()
  const id = useId()
  const user = me.user
  // One source with Preferences › Language: this browser's UI language.
  const storedLang = localeSettings().uiLanguage
  const [name, setName] = useState(user.name)
  const [lang, setLang] = useState(storedLang)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const [sent, setSent] = useState(false)
  const nameDirty = name.trim() !== user.name
  const dirty = nameDirty || lang !== storedLang
  const nameError = nameDirty && !name.trim() ? t('Enter your name.') : undefined

  const group = useDirtyGroup(t('Profile'), {
    dirty,
    saving,
    invalid: !!nameError,
    onDiscard: () => {
      setName(user.name)
      setLang(storedLang)
      setError(undefined)
    },
    onSave: async () => {
      setSaving(true)
      setError(undefined)
      try {
        await updateProfile({
          name: name.trim(),
          ...(lang !== storedLang ? { locale: lang } : {}),
        })
        if (lang !== storedLang) {
          // Strings are loaded per page: a new language needs a reload.
          setStoredUiLanguage(lang as UiLanguage)
          window.location.reload()
        }
        toast({ title: t('Changes saved'), tone: 'success' })
      } catch (e) {
        setError(errorText(e))
      } finally {
        setSaving(false)
      }
    },
  })

  async function resend() {
    try {
      await requestEmailVerification()
      setSent(true)
      toast({ title: t('Link sent to {email}', { email: user.email }), tone: 'success' })
    } catch (e) {
      setError(errorText(e))
    }
  }

  return (
    <FormPage
      title={t('Profile')}
      banner={error && <Banner tone="danger">{error}</Banner>}
      aside={<ProfileAside user={user} />}
    >
      {/* No group title: the tab already says "Profile". */}
      <Group>
        <Row label={t('Name')} htmlFor={`${id}-name`}>
          <Input
            id={`${id}-name`}
            className={cn('w-64 max-sm:w-44', nameDirty && 'border-fg')}
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={200}
            autoComplete="name"
            aria-invalid={!!nameError || undefined}
            aria-describedby={nameError ? `${id}-name-err` : undefined}
          />
        </Row>
        {nameError && (
          <p
            id={`${id}-name-err`}
            className="px-(--card-p) pb-2 text-right text-callout text-danger"
          >
            {nameError}
          </p>
        )}
        <Row
          label={t('Email')}
          description={
            user.email_verified
              ? t('To change it, ask an administrator.')
              : t('Confirm it to join other organizations.')
          }
        >
          <span className="flex min-w-0 flex-col items-end gap-1">
            <span className="max-w-full truncate text-body text-fg">{user.email}</span>
            {user.email_verified ? (
              <Badge variant="success">
                <Check aria-hidden="true" />
                {t('Verified')}
              </Badge>
            ) : (
              <span className="flex items-center gap-2 text-callout">
                <span className="text-warning-subtle-fg">
                  <AlertTriangle aria-hidden="true" className="mr-1 inline size-3.5 align-[-2px]" />
                  {t('Not verified')}
                </span>
                {setup.data?.email && (
                  <Button size="sm" variant="ghost" disabled={sent} onClick={() => void resend()}>
                    {sent ? t('Link sent') : t('Resend link')}
                  </Button>
                )}
              </span>
            )}
          </span>
        </Row>
        <Row
          label={t('Language')}
          description={t('Also the language of your emails.')}
          htmlFor={`${id}-lang`}
        >
          <Select
            id={`${id}-lang`}
            className="w-56 shrink-0 max-sm:w-40"
            value={lang}
            onValueChange={setLang}
            options={UI_LANGUAGES.map((l) => ({ value: l, label: languageName(l) }))}
          />
        </Row>
        <GroupSaveActions group={group} />
      </Group>

      <Group title={t('Organizations')}>
        {me.orgs.length === 0 && <Row label={t('You’re not in an organization yet.')} />}
        {me.orgs.map((o) => (
          <Row
            key={o.id}
            label={o.name}
            description={`${roleLabel(o.role)}${
              o.visitor_data && ['analyst', 'viewer'].includes(o.role)
                ? ` · ${t('visitor data')}`
                : ''
            }`}
          >
            {me.orgs.length > 1 &&
              (o.id === current?.id ? (
                <Badge>{t('Current')}</Badge>
              ) : (
                <Button
                  size="sm"
                  aria-label={t('Switch to {name}', { name: o.name })}
                  onClick={() => {
                    setCurrentOrg(o.id)
                    void qc.invalidateQueries({ queryKey: keys.org() })
                    toast({ title: t('Switched to {name}', { name: o.name }), tone: 'success' })
                  }}
                >
                  {t('Switch')}
                </Button>
              ))}
          </Row>
        ))}
      </Group>
    </FormPage>
  )
}

function ProfileAside({ user }: { user: MeUser }) {
  return (
    <Aside title={t('Account')}>
      <div className="flex items-center gap-3">
        <Avatar size="lg">{initials(user.name, user.email)}</Avatar>
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-body font-medium text-fg">{user.name || user.email}</span>
          {user.name && <span className="truncate text-callout text-fg-muted">{user.email}</span>}
        </span>
      </div>
      <FactList
        facts={[
          { label: t('Signed in with'), value: methodLabel(user.auth_method) },
          { label: t('2-step verification'), value: <TwoStep on={twoStepOn(user)} /> },
          ...(user.created_at
            ? [{ label: t('Account created'), value: formatDate(user.created_at) }]
            : []),
        ]}
      />
      <p className="text-callout text-fg-muted">
        {tr('Passkeys, password and where you’re signed in: {link}.', {
          link: (
            <Link to="/settings/$pane" params={{ pane: 'security' }} className="link text-fg">
              {t('Sign-in & security')}
            </Link>
          ),
        })}
      </p>
    </Aside>
  )
}

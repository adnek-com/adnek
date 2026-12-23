import { useNavigate } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { toast } from '@/components/ui/toast'
import { t } from '@/lib/i18n'
import { errorText, setCurrentOrg } from './api'
import { useCreateOrg } from './mutations'

// Its own module: the account menu (in the shell) opens it, the org-general pane is a lazy chunk.

export const MAX_ORG_NAME = 200

export const orgNameError = (name: string) =>
  name.trim() ? undefined : t('Enter a name for the organization.')

/** "Create organization…" (account menu): name it, become its owner, switch to it. */
export function CreateOrgDialog({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [tried, setTried] = useState(false)
  const create = useCreateOrg((o) => {
    setCurrentOrg(o.id)
    toast({ title: t('{name} created', { name: o.name }), tone: 'success' })
    onClose()
    navigate({ to: '/settings/$pane', params: { pane: 'org-general' } })
  })
  const error = tried ? orgNameError(name) : undefined
  useEffect(() => create.reset, [create.reset])

  return (
    <Dialog open onOpenChange={(o) => !o && !create.isPending && onClose()}>
      <DialogContent size="md">
        <form
          onSubmit={(e) => {
            e.preventDefault()
            setTried(true)
            if (!orgNameError(name) && !create.isPending) create.mutate(name.trim())
          }}
          className="flex flex-col gap-4"
        >
          <DialogHeader>
            <DialogTitle>{t('Create organization')}</DialogTitle>
            <DialogDescription>
              {t(
                'One per company, with its own websites, apps, members and settings. Agencies create one per client. You become its owner.',
              )}
            </DialogDescription>
          </DialogHeader>
          {create.error && <Banner tone="danger">{errorText(create.error)}</Banner>}
          <Field label={t('Name')} error={error}>
            <Input
              value={name}
              maxLength={MAX_ORG_NAME}
              autoComplete="organization"
              autoFocus
              onChange={(e) => {
                create.reset()
                setName(e.target.value)
              }}
            />
          </Field>
          <DialogFooter>
            <Button onClick={onClose} disabled={create.isPending}>
              {t('Cancel')}
            </Button>
            <Button type="submit" variant="primary" loading={create.isPending}>
              {t('Create organization')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

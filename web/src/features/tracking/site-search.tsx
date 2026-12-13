import { useState } from 'react'
import { Group, Row, Value } from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Input } from '@/components/ui/input'
import { toast } from '@/components/ui/toast'
import { EditRow } from '@/features/sites/site-general-pane'
import { ApiError, type Site } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { parseParams, useSaveSiteSearch, useSiteSearch } from './tracking-api'

/**
 * Site › Tracking & snippets › Site search: the query parameters whose value marks a
 * pageview as a search. An edit-in-place form group like the tracking domain.
 */
export function SiteSearch({ site, canManage }: { site: Site; canManage: boolean }) {
  const q = useSiteSearch(site.id)
  if (!q.data) return null
  return <SiteSearchForm key={site.id} site={site} canManage={canManage} stored={q.data.params} />
}

function SiteSearchForm({
  site,
  canManage,
  stored,
}: {
  site: Site
  canManage: boolean
  stored: string[]
}) {
  const save = useSaveSiteSearch(site.id)
  const [value, setValue] = useState(stored.join(', '))
  const params = parseParams(value)
  const edited = canManage && params.join(',') !== stored.join(',')
  const bad = params.find((p) => /[&=#?]/.test(p) || p.length > 100)
  const error =
    (bad && t('“{bad}” is not a parameter name.', { bad })) ||
    (params.length > 20 && t('At most 20 parameters.')) ||
    (save.error instanceof ApiError && save.error.status === 422 ? save.error.message : undefined)

  const group = useDirtyGroup(t('Internal search'), {
    dirty: edited,
    onSave: () =>
      save.mutate(params, {
        onSuccess: (d) => {
          setValue(d.params.join(', '))
          toast({
            title: d.params.length
              ? t('Internal search parameters saved')
              : t('Search detection off'),
            tone: 'success',
          })
        },
      }),
    onDiscard: () => {
      save.reset()
      setValue(stored.join(', '))
    },
    saving: save.isPending,
    invalid: Boolean(bad) || params.length > 20,
  })

  const footer = t(
    'Search pages that keep the keyword out of the URL, or know their result count, call {command}. Reports: Traffic › Internal search.',
    { command: "adnek('search', keyword, category, results)" },
  )
  return (
    <Group id="site-search" title={t('Internal search')} footer={footer}>
      {canManage ? (
        <>
          <EditRow
            label={t('Search parameters')}
            helper={t(
              'A pageview whose URL has one of these with a value is a search on {domain}. Empty: no detection.',
              { domain: site.domain },
            )}
            error={error || undefined}
            edited={edited}
          >
            <Input
              value={value}
              onChange={(e) => {
                save.reset()
                setValue(e.target.value)
              }}
              placeholder={t('q, query, s, search, keyword')}
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
              className={value ? 'font-mono' : undefined}
            />
          </EditRow>
          <GroupSaveActions group={group} />
        </>
      ) : (
        <Row label={t('Search parameters')}>
          <Value>{stored.length ? stored.join(', ') : t('None')}</Value>
        </Row>
      )}
    </Group>
  )
}

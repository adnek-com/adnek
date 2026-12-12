import { useState } from 'react'
import { ReportIndex } from '@/components/layout/ledger'
import { Toolbar } from '@/components/layout/toolbar'
import { Input } from '@/components/ui/input'
import { t } from '@/lib/i18n'
import { usePageTitle } from '@/lib/page-title'
import { useSite } from './site-context'

/**
 * Phone "Reports" tab (navigation.md §9.1): the same ledger as a page (44 px rows, full delta
 * column) with its own search field. A destination, not a "More" overflow.
 */
export function ReportsList() {
  const { site } = useSite()
  usePageTitle(t('Reports'), site.name)
  const [q, setQ] = useState('')
  return (
    <>
      <Toolbar title={t('Reports')} />
      <div className="mb-3">
        <label htmlFor="reports-search" className="sr-only">
          {t('Search reports')}
        </label>
        <Input
          id="reports-search"
          type="search"
          placeholder={t('Search reports…')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      </div>
      <ReportIndex site={site} variant="page" filter={q} />
    </>
  )
}

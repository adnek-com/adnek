import { isRedirect } from '@tanstack/react-router'
import { describe, expect, it } from 'vitest'
import { getLastSite, setLastSite } from '@/lib/last-site'
import { Route, type SettingsSearch } from '@/routes/_app.settings.$pane'

const validate = Route.options.validateSearch as (s: Record<string, unknown>) => SettingsSearch
const beforeLoad = (pane: string, search: SettingsSearch) => {
  try {
    Route.options.beforeLoad?.({ params: { pane }, search } as never)
  } catch (e) {
    return e
  }
}

describe('/settings/$pane?site= (MCP settings_urls)', () => {
  it('selects the site for the site panes, then drops the parameter', () => {
    setLastSite(1)
    const search = validate({ site: '7', status: 'invited' })
    expect(search.site).toBe(7)
    const r = beforeLoad('privacy', search)
    expect(isRedirect(r)).toBe(true)
    expect(
      (r as { options: { params: unknown; search: unknown; replace: boolean } }).options,
    ).toMatchObject({
      params: { pane: 'privacy' },
      search: { status: 'invited', action: undefined },
      replace: true,
    })
    expect(getLastSite()).toBe(7)
  })

  it('ignores ids that are not site ids and leaves the selection alone', () => {
    setLastSite(3)
    for (const site of ['x', '-1', '0', '1.5']) expect(validate({ site }).site).toBeUndefined()
    expect(beforeLoad('privacy', validate({}))).toBeUndefined()
    expect(getLastSite()).toBe(3)
  })
})

import { describe, expect, it } from 'vitest'
import { type CompliancePreset, presetChanges } from './gdpr-api'
import type { Privacy } from './privacy-api'

const saved = {
  retention_months: 25,
  respect_dnt: true,
  store_ip_none: false,
  consent_mode: 'optional',
  location_detail: 'city',
  user_id_enabled: true,
  cross_domain_linking: false,
} as Privacy

const strict = {
  id: 'strict_eu',
  name: 'Strict EU',
  summary: '',
  guarantees: [],
  caveats: [],
  settings: {
    retention_months: 6,
    respect_dnt: true,
    store_ip_none: false,
    consent_mode: 'optional',
    location_detail: 'country',
    user_id_enabled: false,
    cross_domain_linking: false,
  },
} as CompliancePreset

describe('presetChanges', () => {
  it('lists only the settings the preset changes, current → new', () => {
    expect(presetChanges(saved, strict)).toEqual([
      { label: 'Keep data for', from: '25 months', to: '6 months' },
      { label: 'Location detail', from: 'City', to: 'Country only' },
      { label: 'User IDs', from: 'On', to: 'Off' },
    ])
  })
  it('ignores switches a preset leaves alone', () => {
    const standard = {
      ...strict,
      settings: {
        ...strict.settings,
        retention_months: 25,
        location_detail: 'city',
        user_id_enabled: undefined,
        cross_domain_linking: undefined,
      },
    } as CompliancePreset
    expect(presetChanges(saved, standard)).toEqual([])
  })
})

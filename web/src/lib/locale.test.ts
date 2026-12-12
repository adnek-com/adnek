import { afterEach, describe, expect, it } from 'vitest'
import {
  browserUiLanguage,
  formattingLocale,
  localeSettings,
  regionOf,
  setLocaleSettings,
} from './locale'

afterEach(() => localStorage.clear())

describe('locale', () => {
  it('region subtag of a browser language', () => {
    expect(regionOf('de-DE')).toBe('DE')
    expect(regionOf('zh-Hant-TW')).toBe('TW')
    expect(regionOf('en')).toBe('')
    expect(regionOf('not a tag')).toBe('')
  })

  it('formatting locale = uiLanguage-region', () => {
    expect(formattingLocale({ uiLanguage: 'en', region: 'DE' })).toBe('en-DE')
    expect(formattingLocale({ uiLanguage: 'en', region: '' })).toBe('en')
  })

  it('defaults: UI language and region from the browser (de-DE → de-DE, fr-FR → en-FR)', () => {
    expect(localeSettings('de-DE')).toEqual({ uiLanguage: 'de', region: 'DE' })
    expect(localeSettings('fr-FR').region).toBe('FR')
    expect(localeSettings('en')).toEqual({ uiLanguage: 'en', region: '' })
  })

  it('stored choices win and set <html lang>', () => {
    setLocaleSettings({ uiLanguage: 'en', region: 'US' })
    expect(localeSettings('de-DE')).toEqual({ uiLanguage: 'en', region: 'US' })
    expect(document.documentElement.lang).toBe('en')
    setLocaleSettings({ uiLanguage: 'xx', region: '' })
    expect(localeSettings('de-DE').uiLanguage).toBe('de') // unsupported UI language falls back to the browser's
  })

  it('browser UI language: first supported base language, else en', () => {
    expect(browserUiLanguage(['fr-FR', 'de-AT'])).toBe('de')
    expect(browserUiLanguage(['fr-FR'])).toBe('en')
  })
})

import { useSyncExternalStore } from 'react'

/** Appearance preference (§3.1). `system` means no stored key: the OS decides, live. */
export type ThemePreference = 'system' | 'light' | 'dark'
export type Density = 'comfortable' | 'compact'

const THEME_KEY = 'adnek_theme'
const DENSITY_KEY = 'adnek_density'
const listeners = new Set<() => void>()
const media = typeof matchMedia === 'function' ? matchMedia('(prefers-color-scheme: dark)') : null

function read(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function write(key: string, value: string | null): void {
  try {
    if (value === null) localStorage.removeItem(key)
    else localStorage.setItem(key, value)
  } catch {
    // Storage blocked (private mode): the choice lasts for this page only.
  }
}

export function getThemePreference(): ThemePreference {
  const item = read(THEME_KEY)
  return item === 'light' || item === 'dark' ? item : 'system'
}

/** Applies the effective theme to <html>; the pre-paint script public/theme-init.js does the same. */
function apply(): void {
  const pref = getThemePreference()
  const dark = pref === 'dark' || (pref === 'system' && !!media?.matches)
  document.documentElement.classList.toggle('dark', dark)
  for (const l of listeners) l()
}

media?.addEventListener('change', () => {
  if (getThemePreference() === 'system') apply()
})

export function setThemePreference(pref: ThemePreference): void {
  write(THEME_KEY, pref === 'system' ? null : pref)
  apply()
}

export function getDensity(): Density {
  return read(DENSITY_KEY) === 'compact' ? 'compact' : 'comfortable'
}

export function setDensity(density: Density): void {
  write(DENSITY_KEY, density === 'compact' ? 'compact' : null)
  if (density === 'compact') document.documentElement.dataset.density = 'compact'
  else delete document.documentElement.dataset.density
  for (const l of listeners) l()
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

const isDark = () => document.documentElement.classList.contains('dark')

/** Whether the effective theme is dark (follows the OS live when the preference is system). */
export function useIsDark(): boolean {
  return useSyncExternalStore(subscribe, isDark, () => false)
}

export function useThemePreference(): ThemePreference {
  return useSyncExternalStore(subscribe, getThemePreference, () => 'system')
}

export function useDensity(): Density {
  return useSyncExternalStore(subscribe, getDensity, () => 'comfortable')
}

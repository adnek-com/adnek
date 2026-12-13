/**
 * ECharts themes (design-system §4.9). Hex only: zrender cannot parse oklch(). The values mirror
 * the tokens in styles.css; keep both in sync.
 */
import { registerTheme } from 'echarts/core'

export interface ChartTokens {
  surface: string
  fg: string
  fgMuted: string
  fgSubtle: string
  grid: string
  axis: string
  crosshair: string
  border: string
  raised: string
  compare: string
  other: string
  sparkline: string
  series: readonly string[]
  areaOpacity: number
  /** Map land / cells without data (--muted). */
  noData: string
  /** A measured zero in a sequential scale (--selected). */
  zero: string
}

export const lightTokens: ChartTokens = {
  surface: '#ffffff',
  fg: '#0e1012',
  fgMuted: '#5e646a',
  fgSubtle: '#62686e',
  grid: '#e6e9ec',
  axis: '#ccd0d4',
  crosshair: '#ccd0d4',
  border: '#dde0e3',
  raised: '#ffffff',
  compare: '#8d9399',
  other: '#80868c',
  sparkline: '#80868c',
  series: ['#0e9384', '#e2702e', '#3e74e0', '#bf8a0c', '#d6509a', '#5f9a2a', '#7c5ce6', '#dc4a4a'],
  areaOpacity: 0.1,
  noData: '#eef0f3',
  zero: '#e6e9ec',
}

export const darkTokens: ChartTokens = {
  surface: '#15171a',
  fg: '#f5f7f9',
  fgMuted: '#a0a5ab',
  fgSubtle: '#969ba1',
  grid: '#222629',
  axis: '#34383d',
  crosshair: '#43484e',
  border: '#282c30',
  raised: '#1c1e21',
  compare: '#6e747a',
  other: '#70767c',
  sparkline: '#70767c',
  series: ['#1fae9d', '#e8793a', '#5b8ff0', '#c99415', '#e0649f', '#6fae38', '#9580f0', '#ea5f5f'],
  areaOpacity: 0.14,
  noData: '#222629',
  zero: '#282c30',
}

/** prefers-contrast: more: stronger grid/axis and secondary text (§3.2). */
export const contrastLightTokens: ChartTokens = {
  ...lightTokens,
  fgMuted: '#43484e',
  fgSubtle: '#5e646a',
  grid: '#ccd0d4',
  axis: '#80868c',
  crosshair: '#80868c',
  border: '#80868c',
  compare: '#80868c',
  other: '#70767c',
}

export const contrastDarkTokens: ChartTokens = {
  ...darkTokens,
  fgMuted: '#ccd0d4',
  fgSubtle: '#a0a5ab',
  grid: '#34383d',
  axis: '#70767c',
  crosshair: '#70767c',
  border: '#70767c',
  compare: '#80868c',
  other: '#80868c',
}

const FONT = 'Geist, "Geist Fallback", system-ui, sans-serif'

export function echartsTheme(item: ChartTokens) {
  const tick = { color: item.fgSubtle, fontSize: 12, fontFamily: FONT }
  return {
    color: [...item.series],
    backgroundColor: 'transparent',
    textStyle: { fontFamily: FONT, color: item.fg },
    animationDuration: 300,
    // §3.8: charts animate on first render only; data updates never animate.
    animationDurationUpdate: 0,
    animationEasing: 'cubicOut',
    grid: { left: 8, right: 8, top: 12, bottom: 8 },
    categoryAxis: {
      axisLine: { show: true, lineStyle: { color: item.axis, width: 1 } },
      axisTick: { show: false },
      axisLabel: { ...tick, hideOverlap: true },
      splitLine: { show: false },
    },
    valueAxis: {
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: tick,
      splitNumber: 4,
      splitLine: { lineStyle: { color: item.grid, width: 1, type: 'solid' } },
    },
    timeAxis: {
      axisLine: { show: true, lineStyle: { color: item.axis, width: 1 } },
      axisTick: { show: false },
      axisLabel: { ...tick, hideOverlap: true },
      splitLine: { show: false },
    },
    line: {
      symbol: 'circle',
      symbolSize: 8,
      showSymbol: false,
      smooth: false,
      lineStyle: { width: 2, cap: 'round', join: 'round' },
    },
    bar: { barMaxWidth: 24, itemStyle: { borderRadius: [4, 4, 0, 0] } },
    legend: {
      left: 0,
      top: 0,
      icon: 'roundRect',
      itemWidth: 8,
      itemHeight: 8,
      itemGap: 16,
      textStyle: { color: item.fgMuted, fontSize: 12, fontFamily: FONT },
    },
    tooltip: {
      trigger: 'axis',
      backgroundColor: item.raised,
      borderColor: item.border,
      borderWidth: 1,
      padding: [8, 12],
      extraCssText: 'border-radius:8px;box-shadow:var(--elev-floating);',
      textStyle: { color: item.fg, fontSize: 13, fontFamily: FONT },
      axisPointer: { type: 'line', lineStyle: { color: item.crosshair, width: 1, type: 'solid' } },
    },
  }
}

export type ChartThemeName =
  | 'adnek-light'
  | 'adnek-dark'
  | 'adnek-light-contrast'
  | 'adnek-dark-contrast'

let registered = false
/** Registers the four themes once (idempotent). */
export function registerChartThemes(): void {
  if (registered) return
  registerTheme('adnek-light', echartsTheme(lightTokens))
  registerTheme('adnek-dark', echartsTheme(darkTokens))
  registerTheme('adnek-light-contrast', echartsTheme(contrastLightTokens))
  registerTheme('adnek-dark-contrast', echartsTheme(contrastDarkTokens))
  registered = true
}

export function themeName(dark: boolean, contrast: boolean): ChartThemeName {
  return `adnek-${dark ? 'dark' : 'light'}${contrast ? '-contrast' : ''}` as ChartThemeName
}

export function tokensFor(dark: boolean, contrast: boolean): ChartTokens {
  if (contrast) return dark ? contrastDarkTokens : contrastLightTokens
  return dark ? darkTokens : lightTokens
}

/**
 * Line series draw no symbols beyond two days, so a value between two gaps (a rate on a lone day with
 * visitors) would be invisible: such series show their symbols.
 */
export function showLineSymbols(values: (number | null)[]): boolean {
  return (
    values.length <= 2 ||
    values.some((v, i) => v != null && values[i - 1] == null && values[i + 1] == null)
  )
}

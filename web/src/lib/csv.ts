/**
 * One CSV cell. Text starting with = + - @ tab or CR is prefixed with ' (OWASP CSV injection), so a tracked
 * value such as `=HYPERLINK(…)` stays text in Excel and LibreOffice; plain numbers (-5) are left alone.
 */
export function csvCell(v: string): string {
  const safe = /^[=+\-@\t\r]/.test(v) && Number.isNaN(Number(v)) ? `'${v}` : v
  return /[",\r\n]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

/** CSV with a comment line naming the scope, so an export says what it contains. */
export function toCsv(header: string[], rows: string[][], scope: string): string {
  return [`# ${scope}`, header, ...rows]
    .map((r) => (typeof r === 'string' ? csvCell(r) : r.map(csvCell).join(',')))
    .join('\n')
}

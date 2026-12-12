import type * as React from 'react'

/**
 * The text widget's Markdown subset (dashboards.md §4): # headings, paragraphs, - / 1. lists,
 * **bold**, *italic*, `code` and [links](https://…). Rendered to React elements only — raw HTML is
 * text, never markup — so nothing in a note can execute. Links are http(s)/mailto only and open in
 * a new tab without a referrer.
 */
export function Markdown({ text }: { text: string }) {
  const blocks: React.ReactNode[] = []
  const lines = text.replace(/\r\n?/g, '\n').split('\n')
  let i = 0
  while (i < lines.length) {
    const line = lines[i] as string
    const h = line.match(/^(#{1,3})\s+(.*)$/)
    if (h) {
      const Tag = (['h3', 'h4', 'h5'] as const)[(h[1] as string).length - 1] ?? 'h5'
      blocks.push(
        <Tag key={i} className="mt-2 text-headline text-fg first:mt-0">
          {inline(h[2] as string)}
        </Tag>,
      )
      i++
    } else if (/^\s*([-*]|\d+\.)\s+/.test(line)) {
      const ordered = /^\s*\d+\./.test(line)
      const items: React.ReactNode[] = []
      while (i < lines.length && /^\s*([-*]|\d+\.)\s+/.test(lines[i] as string)) {
        items.push(
          <li key={i}>{inline((lines[i] as string).replace(/^\s*([-*]|\d+\.)\s+/, ''))}</li>,
        )
        i++
      }
      blocks.push(
        ordered ? (
          <ol key={i} className="list-decimal pl-5">
            {items}
          </ol>
        ) : (
          <ul key={i} className="list-disc pl-5">
            {items}
          </ul>
        ),
      )
    } else if (line.trim() === '') {
      i++
    } else {
      const para: string[] = []
      while (
        i < lines.length &&
        (lines[i] as string).trim() !== '' &&
        !/^(#{1,3}\s|\s*([-*]|\d+\.)\s+)/.test(lines[i] as string)
      ) {
        para.push(lines[i] as string)
        i++
      }
      blocks.push(<p key={i}>{inline(para.join(' '))}</p>)
    }
  }
  return <div className="flex flex-col gap-2 text-body text-fg">{blocks}</div>
}

const SAFE_URL = /^(https?:\/\/|mailto:)/i

/** Inline spans: code first (no formatting inside), then links, bold, italic. */
export function inline(s: string): React.ReactNode[] {
  const out: React.ReactNode[] = []
  const re = /`([^`]+)`|\[([^\]]+)\]\(([^)\s]+)\)|\*\*([^*]+)\*\*|\*([^*]+)\*|_([^_]+)_/g
  let last = 0
  let k = 0
  for (const m of s.matchAll(re)) {
    if (m.index > last) out.push(s.slice(last, m.index))
    const [all, code, label, href, bold, em1, em2] = m
    if (code !== undefined)
      out.push(
        <code key={k++} className="rounded-sm bg-muted px-1 font-mono text-callout">
          {code}
        </code>,
      )
    else if (label !== undefined && href !== undefined)
      out.push(
        SAFE_URL.test(href) ? (
          <a
            key={k++}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="text-fg underline decoration-border-input underline-offset-3 hover:decoration-fg"
          >
            {inline(label)}
          </a>
        ) : (
          all
        ),
      )
    else if (bold !== undefined) out.push(<strong key={k++}>{inline(bold)}</strong>)
    else out.push(<em key={k++}>{inline((em1 ?? em2) as string)}</em>)
    last = m.index + all.length
  }
  if (last < s.length) out.push(s.slice(last))
  return out
}

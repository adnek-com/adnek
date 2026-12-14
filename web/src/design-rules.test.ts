import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import * as ts from 'typescript'
import { describe, expect, it } from 'vitest'

const files = (dir: string): string[] =>
  readdirSync(dir).flatMap((f) => {
    const p = join(dir, f)
    if (statSync(p).isDirectory()) return files(p)
    return /\.(tsx?|css)$/.test(f) && !f.includes('.test.') ? [p] : []
  })

const sources = () => files(join(__dirname))

describe('design rules in the source', () => {
  // design-system G9: mixing two hues in oklch interpolates the hue angle (red + neutral
  // blue-grey renders violet). Mixing with `transparent` is fine: it has no hue to interpolate.
  it('mixes two colours in oklab, never oklch', () => {
    const bad = sources()
      .flatMap((p) =>
        [...readFileSync(p, 'utf8').matchAll(/color-mix\(in[ _]oklch(?:[^()]|\([^()]*\))*\)/g)].map(
          (m) => `${p}: ${m[0]}`,
        ),
      )
      .filter((m) => !/transparent/.test(m))
    expect(bad).toEqual([])
  })

  // overflow:hidden makes a card the scroller of the table's sticky header, which then sits
  // --toolbar-h below its place over the rows (ui-review blocker: Dashboards list). Use clip.
  it('never wraps a DataTable in an overflow-hidden card', () => {
    const bad = sources().filter((p) => {
      const src = readFileSync(p, 'utf8')
      return src.includes('<DataTable') && /<Card className="[^"]*\boverflow-hidden\b/.test(src)
    })
    expect(bad).toEqual([])
  })

  // Chrome ignores autocomplete="off" on password inputs and fills the saved sign-in password (and the email
  // into the field before it) into secret fields like the SSO client secret. Secret inputs use "new-password".
  it('never marks a password input autocomplete="off"', () => {
    const bad = sources().filter((p) =>
      /type="password"\s+autoComplete="off"|autoComplete="off"\s+type="password"/.test(
        readFileSync(p, 'utf8'),
      ),
    )
    expect(bad).toEqual([])
  })

  // design-system §2: no sparkle icons (ui-review: Transitions used one for AI assistants).
  it('imports no sparkle icon', () => {
    const bad = sources().filter((p) =>
      /import \{[^}]*\b\w*Sparkles?\b[^}]*\} from 'lucide-react'/.test(readFileSync(p, 'utf8')),
    )
    expect(bad).toEqual([])
  })

  // ui-refinement-v3 §2.8: every number goes through lib/format.ts (one set of separators).
  it('formats numbers only in lib/format.ts and lib/locale.ts', () => {
    const bad = sources().filter(
      (p) =>
        !/[\\/]lib[\\/](format|locale)\.ts$/.test(p) &&
        readFileSync(p, 'utf8').includes('new Intl.NumberFormat'),
    )
    expect(bad).toEqual([])
  })

  // ui-refinement-v3 §2.9: features use tokens and components only.
  it('has no colour literals or ad-hoc sizes in features', () => {
    const bad = sources()
      .filter((p) => /[\\/]features[\\/]/.test(p))
      .flatMap((p) =>
        [
          ...readFileSync(p, 'utf8').matchAll(
            /#[0-9a-fA-F]{6}\b|\bbg-white\b|\btext-\[|min-\[\d+px\]/g,
          ),
        ].map((m) => `${p}: ${m[0]}`),
      )
    expect(bad).toEqual([])
  })

  // design-system §4.10 (i18n): user-facing JSX text goes through t()/tr(). Literal text is only
  // allowed inside code and key caps, plus the wordmark.
  // Parses every .tsx file: slower than the default 5 s while the whole suite runs in parallel.
  it('has no raw text in JSX outside code', { timeout: 20_000 }, () => {
    const allowed = new Set(['adnek', 'DB-IP'])
    const bad = sources()
      .filter((p) => p.endsWith('.tsx'))
      .flatMap((p) => {
        const sf = ts.createSourceFile(
          p,
          readFileSync(p, 'utf8'),
          ts.ScriptTarget.Latest,
          true,
          ts.ScriptKind.TSX,
        )
        const out: string[] = []
        const visit = (n: ts.Node) => {
          if (ts.isJsxText(n) && /\p{L}{2,}/u.test(n.text) && !allowed.has(n.text.trim())) {
            const tag = ts.isJsxElement(n.parent) ? n.parent.openingElement.tagName.getText() : ''
            if (!/^(code|Code|kbd|Kbd|pre)$/.test(tag)) out.push(`${p}: ${n.text.trim()}`)
          }
          ts.forEachChild(n, visit)
        }
        visit(sf)
        return out
      })
    expect(bad).toEqual([])
  })

  // §4.10: accessible names, tooltips and placeholders are user-facing too. A literal or template with
  // words fails; code-like values (URLs, ids, "adkp_…") and the wordmark pass. Helpers and the
  // label/value of settings facts (FactList) are checked too, through ternaries and && / || / ??.
  it('has no raw text in aria-label, title, placeholder, alt, helper or facts', () => {
    const props = /^(aria-label|aria-description|title|placeholder|alt|helper)$/
    const words = (s: string) =>
      (/\p{L}{2,}/u.test(s) || /\be\.g\./.test(s)) &&
      !/^(adnek|[^\s]*[/.:_@\d][^\s]*)$/.test(s.trim())
    const logical = [
      ts.SyntaxKind.AmpersandAmpersandToken,
      ts.SyntaxKind.BarBarToken,
      ts.SyntaxKind.QuestionQuestionToken,
    ]
    // The literal texts an expression can evaluate to.
    const texts = (e: ts.Node): string[] =>
      ts.isJsxExpression(e) || ts.isParenthesizedExpression(e)
        ? e.expression
          ? texts(e.expression)
          : []
        : ts.isConditionalExpression(e)
          ? [...texts(e.whenTrue), ...texts(e.whenFalse)]
          : ts.isBinaryExpression(e) && logical.includes(e.operatorToken.kind)
            ? [...texts(e.left), ...texts(e.right)]
            : ts.isStringLiteral(e) || ts.isNoSubstitutionTemplateLiteral(e)
              ? [e.text]
              : ts.isTemplateExpression(e)
                ? [[e.head.text, ...e.templateSpans.map((s) => s.literal.text)].join(' ')]
                : []
    const bad = sources()
      .filter((p) => p.endsWith('.tsx'))
      .flatMap((p) => {
        const sf = ts.createSourceFile(
          p,
          readFileSync(p, 'utf8'),
          ts.ScriptTarget.Latest,
          true,
          ts.ScriptKind.TSX,
        )
        const out: string[] = []
        const visit = (n: ts.Node) => {
          if (ts.isJsxAttribute(n) && props.test(n.name.getText()) && n.initializer) {
            if (texts(n.initializer).some(words)) out.push(`${p}: ${n.getText()}`)
          }
          if (ts.isJsxAttribute(n) && n.name.getText() === 'facts') {
            const fact = (m: ts.Node) => {
              if (ts.isPropertyAssignment(m) && /^(label|value)$/.test(m.name.getText())) {
                if (texts(m.initializer).some(words)) out.push(`${p}: ${m.getText()}`)
              }
              ts.forEachChild(m, fact)
            }
            fact(n)
          }
          ts.forEachChild(n, visit)
        }
        visit(sf)
        return out
      })
    expect(bad).toEqual([])
  })

  // A keyboard hint ("⌘S saves", "Ctrl K") means nothing on a touch screen: the element that shows
  // one (`isMac ? '⌘S' : …` in its children) hides on coarse pointers, in CSS.
  it('hides keyboard shortcut hints on coarse pointers', () => {
    const bad = sources()
      .filter((p) => p.endsWith('.tsx'))
      .flatMap((p) => {
        const sf = ts.createSourceFile(
          p,
          readFileSync(p, 'utf8'),
          ts.ScriptTarget.Latest,
          true,
          ts.ScriptKind.TSX,
        )
        const out: string[] = []
        const visit = (n: ts.Node) => {
          if (
            ts.isJsxElement(n) &&
            n.children.some(
              (c) => ts.isJsxExpression(c) && /^\(?isMac\s*\?/.test(c.expression?.getText() ?? ''),
            ) &&
            !/pointer-coarse:(hidden|invisible)/.test(n.openingElement.attributes.getText())
          )
            out.push(`${p}:${sf.getLineAndCharacterOfPosition(n.getStart()).line + 1}`)
          ts.forEachChild(n, visit)
        }
        visit(sf)
        return out
      })
    expect(bad).toEqual([])
  })

  // UX-07: JSX drops a line break between children, so `{t('… the closing')}` on one line and
  // `<code>` or `{t('A separate site …')}` on the next render glued ("closing</head>", "both.A").
  // Put the sentence in one tr() string, or add {' '}. A next string that starts with punctuation passes.
  it('never glues a translated sentence to the next text across a line break', () => {
    // A text expression: t(…) / tr(…), or a ternary of them (and strings).
    const text = (e: ts.Expression): boolean =>
      ts.isParenthesizedExpression(e)
        ? text(e.expression)
        : ts.isConditionalExpression(e)
          ? text(e.whenTrue) && text(e.whenFalse)
          : ts.isStringLiteral(e) ||
            (ts.isCallExpression(e) && /^tr?$/.test(e.expression.getText()))
    const isT = (n: ts.Node | undefined) =>
      !!n && ts.isJsxExpression(n) && !!n.expression && text(n.expression)
    const bad = sources()
      .filter((p) => p.endsWith('.tsx'))
      .flatMap((p) => {
        const sf = ts.createSourceFile(
          p,
          readFileSync(p, 'utf8'),
          ts.ScriptTarget.Latest,
          true,
          ts.ScriptKind.TSX,
        )
        const out: string[] = []
        const visit = (n: ts.Node) => {
          if (ts.isJsxElement(n) || ts.isJsxFragment(n)) {
            const kids = n.children
            for (let i = 0; i + 2 < kids.length; i++) {
              const [a, gap, b] = [kids[i], kids[i + 1], kids[i + 2]]
              if (!isT(a) || !gap || !ts.isJsxText(gap) || !gap.containsOnlyTriviaWhiteSpaces)
                continue
              if (!gap.text.includes('\n') || !b) continue
              // The first string ends with its own space ('Created {created} · ').
              const lits = (x: ts.Node, acc: string[] = []) => {
                if (ts.isStringLiteral(x) && x.text) acc.push(x.text)
                ts.forEachChild(x, (c) => void lits(c, acc))
                return acc
              }
              if (a && /\s$/.test(lits(a).at(-1) ?? '')) continue
              const glued =
                (isT(b) && !/^[\s,.;:!?)·]/.test(lits(b)[0] ?? ' ')) ||
                (ts.isJsxElement(b) &&
                  /^(code|strong|em)$/.test(b.openingElement.tagName.getText()))
              if (glued) out.push(`${p}:${sf.getLineAndCharacterOfPosition(b.getStart()).line + 1}`)
            }
          }
          ts.forEachChild(n, visit)
        }
        visit(sf)
        return out
      })
    expect(bad).toEqual([])
  })
})

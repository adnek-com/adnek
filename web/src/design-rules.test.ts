import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import * as ts from 'typescript'
import { describe, expect, it } from 'vitest'

const files = (dir: string): string[] =>
  readdirSync(dir).flatMap((f) => {
    const p = join(dir, f)
    if (statSync(p).isDirectory()) return files(p)
    return /\.(tsx?|css)$/.test(f) && !f.includes('.test.') ? [p] : []
  })

const sources = () => files(join(__dirname))

// Each rule parses every source file; a busy CI runner needs more than the 5 s default.
describe('design rules in the source', { timeout: 30_000 }, () => {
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

  // TanStack Router types routes, params and search; a cast in navigation hides a renamed route or
  // search key from tsc (carry site search with carrySiteSearch from lib/search-params).
  it('casts no navigation to never', () => {
    const bad = sources().filter(
      (p) =>
        // rrweb and ECharts input types, not navigation.
        !/(recording-page|locations-map)\.tsx$/.test(p) &&
        readFileSync(p, 'utf8').includes('as never'),
    )
    expect(bad).toEqual([])
  })

  // Every API error passes through unwrap/apiError, the one place that reports it to the app-wide
  // handler (expired session, sso_required, reauth_required). A hand-checked response.ok skips it.
  it('checks no API response by hand outside lib/api/client.ts', () => {
    const bad = sources().filter(
      (p) =>
        !/[\\/]lib[\\/]api[\\/]client\.ts$/.test(p) &&
        /\bresponse\.ok\b/.test(readFileSync(p, 'utf8')),
    )
    expect(bad).toEqual([])
  })

  // WEBB-11: /api/v1/query results share one cache entry per body (keys.query); statsQuery and
  // useStats are its one query function, so a page only picks staleTime and placeholderData.
  it('posts /api/v1/query only through statsQuery', () => {
    const bad = sources().filter(
      (p) =>
        !/[\\/]lib[\\/]api[\\/]client\.ts$/.test(p) &&
        // The first-event poll has its own key: its arrival invalidates every keys.query() result.
        !/[\\/]overview[\\/]overview\.tsx$/.test(p) &&
        readFileSync(p, 'utf8').includes("POST('/api/v1/query'"),
    )
    expect(bad).toEqual([])
  })

  // A lazily loaded settings pane that something else imports statically lands in the
  // importer's chunk: sso.tsx went into the entry for startSSO. Shared helpers live in their own
  // modules; only another pane or a (code-split) route may import a pane module statically.
  it('imports no settings pane module statically from an eager one', () => {
    const src = join(__dirname)
    const resolve = (from: string, spec: string) =>
      (spec.startsWith('@/') ? join(src, spec.slice(2)) : join(from, '..', spec)).replace(
        /\.tsx?$/,
        '',
      )
    const all = sources().filter((p) => /\.tsx?$/.test(p))
    const lazy = new Set(
      all
        .filter((p) => /[\\/](panes|settings)\.tsx?$/.test(p))
        .flatMap((p) =>
          [...readFileSync(p, 'utf8').matchAll(/\bimport\('(\.{1,2}\/[^']+|@\/[^']+)'\)/g)].map(
            (m) => resolve(p, m[1] as string),
          ),
        ),
    )
    const mayImport = (p: string) =>
      lazy.has(p.replace(/\.tsx?$/, '')) ||
      (/[\\/]routes[\\/]/.test(p) && !/[\\/](__root|_app)\.tsx$/.test(p)) ||
      // The goal report opens the goal editor sheet of the goals pane.
      /[\\/]goals[\\/]goals-report\.tsx$/.test(p)
    const bad = all
      .filter((p) => !mayImport(p))
      .flatMap((p) =>
        [
          ...readFileSync(p, 'utf8').matchAll(
            /^import (?!type )[^']*? from '(\.{1,2}\/[^']+|@\/[^']+)'/gm,
          ),
        ]
          .filter((m) => lazy.has(resolve(p, m[1] as string)))
          .map((m) => `${p}: ${m[1]}`),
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
  it('has no raw text in JSX outside code', () => {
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
          // Default texts of text props (`placeholder = 'Select…'`) and labels glued from fragments
          // (`${name} (archived)`); plain literal labels are product names (SAML 2.0, GTM).
          if (
            (ts.isBindingElement(n) || ts.isParameter(n)) &&
            n.initializer &&
            /^(placeholder|searchPlaceholder|emptyText|label|title)$/.test(n.name.getText()) &&
            texts(n.initializer).some(words)
          )
            out.push(`${p}: ${n.getText()}`)
          if (
            ts.isPropertyAssignment(n) &&
            n.name.getText() === 'label' &&
            /\$\{/.test(n.initializer.getText()) &&
            texts(n.initializer).some(words)
          )
            out.push(`${p}: ${n.getText()}`)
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

  // The styles live in components/ui and styles.css; features compose them.
  it('has no arbitrary radius, hand-rolled card frame, link underline or switch in features', () => {
    const bad = sources()
      .filter((p) => !/[\\/]components[\\/]ui[\\/]/.test(p) && !/styles\.css$/.test(p))
      .flatMap((p) =>
        [
          ...readFileSync(p, 'utf8').matchAll(
            /rounded-(?:[a-z]+-)?\[|overflow-clip rounded-lg border bg-card|decoration-border-input|underline-offset-|appearance-none rounded-full|opacity-60 transition|transition-opacity duration-150/g,
          ),
        ].map((m) => `${p}: ${m[0]}`),
      )
    expect(bad).toEqual([])
  })

  // Copy: an empty or error state's title is a heading, never a sentence with a period ("This
  // page couldn't load", not "This table couldn't load."). A `note` is one running line and exempt.
  it('ends no EmptyState title with a period', () => {
    const bad = sources().flatMap((p) => {
      const s = readFileSync(p, 'utf8')
      return [...s.matchAll(/title=\{t\(\s*(['"])((?:\\.|(?!\1)[^\\])*?)\.\1/g)].flatMap((m) => {
        const before = s.slice(Math.max(0, (m.index ?? 0) - 600), m.index)
        const tags = [...before.matchAll(/<([A-Z]\w*)\b/g)]
        const last = tags.at(-1)
        const tagText = before.slice(last?.index ?? 0)
        return last?.[1] === 'EmptyState' && !/size="note"/.test(tagText) ? [`${p}: ${m[2]}.`] : []
      })
    })
    expect(bad).toEqual([])
  })

  // §3.8 (decision 2026-12-15): a skeleton is static, only live things pulse.
  it('never pulses a skeleton', () => {
    expect(readFileSync(join(__dirname, 'components/ui/skeleton.tsx'), 'utf8')).not.toMatch(/pulse/)
  })

  // Type roles carry their own weight (styles.css --text-*--font-weight): a second weight class drifts.
  it('adds no font-semibold to a type role that is already 600', () => {
    const bad = sources().flatMap((p) =>
      [
        ...readFileSync(p, 'utf8').matchAll(
          /\btext-(?:hero|kpi-display|kpi|title1|title2|headline)\b[^"'`\n]*\bfont-(?:semibold|bold)\b/g,
        ),
      ].map((m) => `${p}: ${m[0]}`),
    )
    expect(bad).toEqual([])
  })

  // Exits and entrances stay on the --ease-out curve; every floating layer exits with data-[state=closed].
  it('has no --ease-exit / --ease-enter and no open-only animation on a floating layer', () => {
    const bad = sources().flatMap((p) => {
      const src = readFileSync(p, 'utf8')
      const out = [...src.matchAll(/--ease-(?:exit|enter)\b/g)].map((m) => `${p}: ${m[0]}`)
      if (/[\\/]components[\\/]ui[\\/](menu|popover|select|dialog|toast)\.tsx$/.test(p)) {
        for (const m of src.matchAll(/data-\[state=open\]:animate-([a-z-]+)/g)) {
          const name = (m[1] ?? '').replace(/-in(?=-|$)/, '-out')
          if (!src.includes(`data-[state=closed]:animate-${name}`))
            out.push(`${p}: no exit for ${m[0]}`)
        }
      }
      return out
    })
    expect(bad).toEqual([])
  })

  // Deprecated colour aliases and unused tokens are deleted, not kept "until pages migrate".
  it('keeps no deprecated token aliases in styles.css', () => {
    const css = readFileSync(join(__dirname, 'styles.css'), 'utf8')
    expect(
      css.match(
        /--color-(?:foreground|muted-foreground|input|primary-foreground|positive|negative|chart-\d):|--set-wide:|--z-inspector:/g,
      ),
    ).toBeNull()
  })

  // §4.10: a template literal rendered as JSX text is user-facing text too ("${days} days").
  it('has no raw words in a template literal rendered as JSX text', () => {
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
          if (ts.isTemplateExpression(n) && ts.isJsxExpression(n.parent)) {
            const statics = [n.head.text, ...n.templateSpans.map((s) => s.literal.text)]
            // Words next to a space are prose ("${days} days"); URLs and attributes have none.
            if (
              statics.some((s) => /\s\p{L}{2,}|\p{L}{2,}\s/u.test(s)) &&
              ts.isJsxElement(n.parent.parent)
            )
              out.push(`${p}: ${n.getText()}`)
          }
          ts.forEachChild(n, visit)
        }
        visit(sf)
        return out
      })
    expect(bad).toEqual([])
  })

  // Toasts and announcements are user-facing text: a template literal or a "+" concatenation with
  // English prose ("${name} deleted") must be a t() key ("{name} deleted"). Code-like statics pass.
  it('builds no prose with template literals or concatenation in toast()/announce()', () => {
    const prose = (s: string) => /\s\p{L}{2,}|\p{L}{2,}\s/u.test(s)
    const calls = /^(toast|announce)$/
    const bad = sources()
      .filter((p) => /\.tsx?$/.test(p) && !/\.test\.tsx?$/.test(p))
      .flatMap((p) => {
        const sf = ts.createSourceFile(
          p,
          readFileSync(p, 'utf8'),
          ts.ScriptTarget.Latest,
          true,
          p.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
        )
        const out: string[] = []
        // Flags prose built inline in an argument; stops at calls (t(...) and friends are fine).
        const scan = (n: ts.Node) => {
          if (ts.isCallExpression(n)) return
          if (
            ts.isTemplateExpression(n) &&
            [n.head.text, ...n.templateSpans.map((s) => s.literal.text)].some(prose)
          )
            out.push(`${p}: ${n.getText()}`)
          if (
            ts.isBinaryExpression(n) &&
            n.operatorToken.kind === ts.SyntaxKind.PlusToken &&
            [n.left, n.right].some((x) => ts.isStringLiteral(x) && prose(x.text))
          )
            out.push(`${p}: ${n.getText()}`)
          ts.forEachChild(n, scan)
        }
        const visit = (n: ts.Node) => {
          if (ts.isCallExpression(n)) {
            const c = n.expression
            const name = ts.isPropertyAccessExpression(c) ? c.expression.getText() : c.getText()
            if (calls.test(name)) for (const a of n.arguments) scan(a)
          }
          ts.forEachChild(n, visit)
        }
        visit(sf)
        return out
      })
    expect(bad).toEqual([])
  })

  // Container rule (WEBB-13): a table column hides by the table's width (`@max-3xl/table:hidden`), a
  // component lays out by its own or the page's width. The viewport says nothing about a narrow card.
  it('hides table columns by the table width, not the viewport', () => {
    // Settings and admin tables still on viewport variants; remove a folder once converted.
    const pending = /features[\\/](iam|privacy|sites|subscriptions)[\\/]/
    const bad = sources()
      .filter((p) => /features[\\/]/.test(p) && !pending.test(p))
      .flatMap((p) =>
        [
          ...readFileSync(p, 'utf8').matchAll(
            /className: [^\n]*'[^']*\b(?:max-)?(?:sm|md|lg|xl):[^']*'/g,
          ),
        ].map((m) => `${p}: ${m[0]}`),
      )
    expect(bad).toEqual([])
  })

  it('reads the viewport only for page toolbars', () => {
    // Toolbars (crumbs, actions) follow the viewport like the shell; everything else measures itself
    // (useMinWidth) or uses container variants. members.tsx is a settings page still to convert.
    const toolbars =
      /(report[\\/]site-toolbar|dashboards[\\/]dashboard-page|errors[\\/]error-group-page|recordings[\\/]recordings-page|iam[\\/]members)\.tsx$/
    const bad = sources().filter(
      (p) =>
        /features[\\/]/.test(p) &&
        !toolbars.test(p) &&
        /useMediaQuery\('\(min-width/.test(readFileSync(p, 'utf8')),
    )
    expect(bad).toEqual([])
  })

  // Org-scoped caches are invalidated by prefix; a hand-written ['org', id, …] drifts from the key
  // the query uses. Build them with keys.org() (lib/api/keys).
  it('writes no org query key by hand', () => {
    const bad = sources().filter(
      (p) =>
        !/lib[\\/]api[\\/]keys\.ts$/.test(p) &&
        /\[\s*['"`]org['"`]\s*[,\]]/.test(readFileSync(p, 'utf8')),
    )
    expect(bad).toEqual([])
  })

  // The shell loads with every page: anything it reaches through static imports, directly or via an
  // *-api.ts or hook, pulls a page module (and ECharts) into the first load. Nav items live in their
  // own *-nav-item files; pages load lazily through their routes (WEBB-1).
  it('keeps page modules and the chart out of the shell', () => {
    const root = join(__dirname)
    const resolve = (from: string, spec: string): string | undefined => {
      const base = spec.startsWith('@/')
        ? join(root, spec.slice(2))
        : spec.startsWith('.')
          ? join(dirname(from), spec)
          : undefined
      if (!base) return undefined // a package
      return ['', '.ts', '.tsx', '/index.ts', '/index.tsx']
        .map((ext) => base + ext)
        .find((p) => existsSync(p) && statSync(p).isFile())
    }
    // Static value imports only: `import type` and type-only specifiers vanish from the bundle.
    const imports = (p: string): string[] => {
      const sf = ts.createSourceFile(p, readFileSync(p, 'utf8'), ts.ScriptTarget.Latest)
      return sf.statements.flatMap((s) => {
        if (ts.isImportDeclaration(s)) {
          const c = s.importClause
          const typeOnly =
            c &&
            (c.isTypeOnly ||
              (!c.name &&
                c.namedBindings &&
                ts.isNamedImports(c.namedBindings) &&
                c.namedBindings.elements.length > 0 &&
                c.namedBindings.elements.every((e) => e.isTypeOnly)))
          return typeOnly ? [] : [(s.moduleSpecifier as ts.StringLiteral).text]
        }
        if (ts.isExportDeclaration(s) && s.moduleSpecifier && !s.isTypeOnly)
          return [(s.moduleSpecifier as ts.StringLiteral).text]
        return []
      })
    }
    const seen = new Set<string>()
    const bad: string[] = []
    const walk = (p: string, via: string) => {
      if (seen.has(p)) return
      seen.add(p)
      const rel = relative(root, p).replaceAll('\\', '/')
      if (/(?:-page|-report|-pages|\/performance)\.tsx?$|components\/ui\/chart\.tsx$/.test(rel))
        bad.push(`${rel} (via ${via})`)
      for (const spec of imports(p)) {
        const next = resolve(p, spec)
        if (next && /\.tsx?$/.test(next)) walk(next, rel)
      }
    }
    walk(join(root, 'routes', '_app.tsx'), 'routes/_app.tsx')
    expect(seen.size).toBeGreaterThan(20)
    expect(bad).toEqual([])
  })
})

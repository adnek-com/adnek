## What and why

<!-- What does this change, and why? Link the issue: Fixes #123 -->

## How it was tested

<!-- Tests added or run, manual steps, screenshots for UI changes. -->

## Checklist

- [ ] Tests for new behaviour, or a test that fails without the fix
- [ ] `go vet ./... && go test ./...`, `pnpm -r typecheck && pnpm -r test`, `pnpm exec biome ci .` pass
- [ ] Generated files committed after API, SQL or dependency changes (`make generate`, `make licenses`)
- [ ] Docs in `docs/` and a line under `## [Unreleased]` in `CHANGELOG.md` for user-visible changes
- [ ] No secrets, `.env` files, test results or build output

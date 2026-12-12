# Developing adnek

For people who change adnek's code. How to set up a development environment, run the tests and open a pull request
is in [CONTRIBUTING.md](../../CONTRIBUTING.md); AI coding agents start at [AGENTS.md](../../AGENTS.md).

| Page | Contents |
|---|---|
| [Architecture overview](architecture.md) | Roles, data flow, principles, stack |
| [Project structure](project-structure.md) | Directory tree, import rules, request flow, recipes (new metric, endpoint, MCP tool, migration, page) |
| [Conventions](conventions.md) | Binding code rules: semantic layer, tenancy, privacy, configuration, tests, generated files |
| [UI guidelines](ui-guidelines.md) | Tokens, number formatting, i18n, card grids, settings templates, accessibility |

User-facing behaviour is documented in the rest of [docs/](../README.md); keep it in step with your change (for
example a new `ADNEK_*` variable goes into [Configuration](../configuration.md)).

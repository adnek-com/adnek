# Security policy

## Supported versions

adnek is an early release (0.0.x). Security fixes go into the latest release only; upgrade to it to receive them
(see [deploy/README.md › Versioning](deploy/README.md#versioning)).

| Version | Supported |
|---|---|
| latest 0.0.x release | yes |
| older releases | no |

From 1.0 on, the latest minor release and the one before it will receive security fixes.

## Reporting a vulnerability

**Please do not open a public issue, pull request or discussion for security problems.**

Report it privately through **GitHub's private vulnerability reporting**: open the repository's **Security** tab and
choose **Report a vulnerability** (`https://github.com/adnek-com/adnek/security/advisories/new`). Only the maintainers see
the report; we discuss it with you there, and the advisory is published from it once a fix is released.

If you cannot use GitHub, open a public issue that says only "security contact requested" (no details), and a
maintainer will offer you another private channel.

Please include:

- the affected version (`adnek version`) and deployment mode (compose, Helm, roles),
- a description of the issue and its impact,
- steps to reproduce or a proof of concept,
- whether the issue is already public or known to others.

Do not include real visitor data, tokens or passwords from a production instance.

## What happens next

| Step | Target |
|---|---|
| Acknowledgement of your report | within 3 working days |
| First assessment (confirmed or not, severity) | within 10 working days |
| Fix released | depends on severity; critical issues are fixed as fast as possible, others within 90 days |
| Public advisory (GitHub Security Advisory, CVE where applicable) | with or after the fixed release |

We coordinate the disclosure date with you and credit you in the advisory unless you prefer to stay anonymous. We
will not take legal action against good-faith research that follows this policy: test only against your own
installation, avoid privacy violations, data destruction and service degradation, and give us reasonable time to fix
the issue before you disclose it.

## Scope

In scope: the `adnek` binary and container image (collector, worker, REST API, MCP server, OAuth authorization
server, web UI, tracker script), the Helm chart and the compose files in this repository.

Out of scope: vulnerabilities in third-party dependencies that do not affect adnek (report them upstream),
self-inflicted misconfiguration that contradicts the [security checklist](docs/operations.md#security-checklist)
(e.g. publishing the metrics port or trusting `10.0.0.0/8` as proxies), and denial of service by sheer traffic volume.

## Hardening

Production guidance: [Installing adnek](docs/install/README.md), [Configuration](docs/configuration.md) (secrets,
trusted proxies, abuse limits) and [Operations](docs/operations.md#security-checklist) (security checklist and
headers). Roles, permissions and sign-in: [Users, roles and SSO](docs/sso-and-users.md). Release images and the Helm
chart are signed with cosign; verify them as shown in [deploy/README.md](deploy/README.md#versioning).

## Known limits (2026-12)

Still open, by design for now:

- Postgres row-level security fails closed: every request is scoped to the one organization it is authorized on, and
  a query without that scope sees no tenant rows. Background jobs and admin commands work across organizations by
  design (system scope); the instance-wide audit log and the personal tokens on your own account are the two
  request paths that read several organizations in one query. Superusers skip row-level security, so it holds only when the
  app may switch to the role `adnek_app` or does not connect as a superuser; adnek logs a warning at startup
  otherwise. The application check (`authz`) and the `org_id` predicate in every ClickHouse query remain the
  primary isolation.
- Without `ADNEK_VALKEY_URL`, sign-in and abuse rate limits are counted per process; with several api replicas they
  allow proportionally more attempts. With Valkey they are shared, and fall back to per-process counts while Valkey
  is unreachable ([Configuration › Abuse limits](docs/configuration.md#abuse-limits)).

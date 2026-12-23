# Users, roles and single sign-on

adnek has organizations, members with roles, grants on single websites and apps, passkeys and two-step verification,
API tokens and per-organization single sign-on (OIDC and SAML 2.0). This page covers what an administrator needs to
set them up.

An organization is one company (one data controller) with its websites and apps. An agency creates one organization
per client and joins each as a member (account menu › Switch organization…), so each client keeps its own owner,
members and data.
The full permission matrix is at the [end of this page](#permission-matrix).

## The first administrator

`adnek bootstrap --admin-email you@example.com` creates the first user (owner of every organization and instance
administrator) and prints a one-time link (24 h) to set the password ([Getting started](getting-started.md)). Two
other ways:

- **Setup URL.** While no user exists the server logs a one-time setup URL (`/setup?token=…`, look for
  `no user exists yet`); it opens a wizard for the admin account, the organization and the first website. A new URL is
  logged at every start and replaces the earlier ones; it works for 24 hours (restart for a new one) and stops working
  once a user exists.
- **Headless.** `ADNEK_ADMIN_EMAIL` plus `ADNEK_ADMIN_PASSWORD_FILE` (or `ADNEK_ADMIN_PASSWORD`) create the
  administrator at start while no user exists; `ADNEK_ADMIN_ORG` names the organization.

Instance administrators read the audit log of every organization (Settings › Instance › Audit log). Grant or revoke the flag with `adnek user instance-admin --email E --grant|--revoke`. By default every
signed-in user may create organizations; `ADNEK_ALLOW_ORG_CREATE=false` restricts that to instance administrators.

## Members and invitations

Owners and admins invite people under Settings › Members. With SMTP configured (`ADNEK_SMTP_URL`,
`ADNEK_MAIL_FROM`) the invitation is emailed; without it the inviter copies the link and passes it on. Inviting
someone as owner, or resending an owner invitation, works only in a browser session with a fresh confirmation
("Confirm it's you"), like promoting a member to owner; API tokens get `403 session_required`. On the command
line: `adnek user create --email E --org-id N [--role viewer]` prints a one-time setup link, and
`adnek user reset-password --email E` prints a reset link (no SMTP needed).

An invitation can be accepted only while its inviter may still grant the role: it stops working when the inviter is
removed, demoted or disabled (enabling them again revives it until it expires).

## Roles

| Role | Level | What it can do |
|---|---|---|
| **Owner** | organization | Everything, including security settings (two-step verification, SSO, sessions) and deleting the organization. Every organization has at least one owner. |
| **Admin** | organization | Manages websites and apps, members, service accounts and integrations. Cannot change security settings or delete the organization. |
| **Analyst** | organization | Sees all reports of all websites and apps and builds goals, funnels, segments, dashboards, alerts and scheduled reports. Cannot change tracking settings or members. |
| **Viewer** | organization | Sees all reports and dashboards of all websites and apps. Can save personal segments and dashboards. |
| **Member** | organization | Belongs to the organization but sees only the websites and apps shared with them individually. |
| **Billing** | organization | Reserved for the hosted service (plan and invoices); sees no analytics data. |
| **Admin for {website or app}** | website or app | For one website or app: everything an Analyst can do, plus tracking settings, exclusions and visitor-level data (`site_admin`). |
| **Analyst for {website or app}** | website or app | For one website or app: same as Analyst (`site_analyst`). |
| **Viewer for {website or app}** | website or app | For one website or app: same as Viewer (`site_viewer`). |

**Visitor data** (the visits log, visitor and user profiles, the live visitor feed) is a separate permission. Owner, Admin and
Admin for a website or app have it; Analyst, Viewer and Analyst or Viewer for a website or app get it only when the
"visitor data" option is set on their membership or grant. Nobody can assign a role above their own, and only owners can change owners. The role
picker shows what each role can and cannot do; the full matrix is
[below](#permission-matrix).

## Sign-in and two-step verification

- **Passkeys** (WebAuthn) are the preferred sign-in and count as two-step verification. They need `ADNEK_SECRET_KEY`
  and a domain name in `ADNEK_BASE_URL` (not an IP address; see `ADNEK_PASSKEY_RP_ID`).
- **Password** (at least 15 characters) plus an **authenticator app** (TOTP) or a passkey as second factor.
  **Recovery codes** (10, single use) replace one lost factor.
- **Require two-step verification** (Settings › Security › Policies, owners): members without a second factor must enrol on
  their next request, and their tokens stop working for that organization until they do.
- Sensitive actions (changing or inviting owners, creating tokens, security settings) ask for a fresh confirmation ("Confirm
  it's you").

### Sign-in protection

Failed passwords are limited per account and client address and per client address ([limits](configuration.md)), and the
account owner is emailed after 10 failures in an hour. Guessing one account from many addresses is slowed down without a
lockout: after 10 failed passwords for an account within 15 minutes, from any addresses, every further password sign-in
and password reset request for that account must carry a proof of work. The server answers `428 pow_required` with a
signed challenge (valid 5 minutes, bound to the account, usable once); the browser finds a counter so that SHA-256 of
`challenge:counter` starts with the requested number of zero bits and retries on its own, showing a short note on the
form. That takes about a second, at most a few seconds on a phone; the difficulty grows with further failures and is
capped. No third-party CAPTCHA is involved. A successful sign-in resets the count.

- Passkeys, single sign-on and API tokens (CLI, REST, MCP) are not affected.
- It also works when adnek is served over plain http (without HTTPS the browser lacks its built-in SHA-256, so the work
  takes a few times longer). Passkeys need HTTPS, so serve adnek over HTTPS in production anyway.
- API clients that sign in with a password solve the same challenge: send the string as `pow` with the repeated request
  ([API](api.md)).
- With several api replicas, set `ADNEK_SECRET_KEY` (challenges are signed with a key derived from it; without it each
  process uses its own random key) and `ADNEK_VALKEY_URL` (shared counts and single use across replicas).

## API tokens and AI clients

| Credential | Prefix | For |
|---|---|---|
| Personal token | `adkp_` | Scripts and local tools acting as you, in one organization (Settings › API & apps › API tokens). |
| Service token | `adks_` | CI, integrations and server-side tracking; belongs to a service account, not a person (Settings › Members › Service accounts, or `adnek token create`). |
| OAuth tokens | `adko_`, `adkr_` | MCP clients such as Claude or ChatGPT, after you approve them on a consent screen; a connection lasts at most 30 days, then the app signs in again. Agents' OAuth clients (client ID `adkc_`) and identity assertion grants get `adko_` access tokens without a refresh token. |

Tokens carry scopes (`stats:read`, `visits:read`, `config:write`, `ingest:write`, …) that can never exceed the
creator's own permissions, and can be limited to single websites and apps (`site_ids`). A token limited to some websites and
apps changes nothing organization-wide (members, invitations, organization settings, all-sites objects such as
calculated metrics), adds no websites or apps, and cannot read organization-level lists that need a manage permission
(tokens, service accounts, embed profiles, data export settings, trash) ([API › Tokens](api.md#tokens)). Default
lifetime is 90 days.
Creating a service account, minting its tokens, changing its role, granting it visitor data or enabling a disabled one
needs a browser session with a fresh sign-in. An API token can still rename, disable or delete it, or withdraw its
visitor data.

OAuth clients only ever get the scopes marked in the OAuth column of the [permission matrix](#permission-matrix) and
`config:write`. Connections to MCP (`/mcp`, never `/api/v1`) can also get `sites:create`, `sites:manage`,
`sites:delete`, `alerts:write`, `members:read`, `members:invite` and `audit:read`. Member, token, security and privacy
management stay in the web UI. Over MCP, every credential (OAuth, personal or service token, local stdio) is also
bounded by the organization's MCP policy: MCP on or off, and a ceiling of what AI clients may do, by default aggregated
reports only. Connecting AI clients and the policy: [Connect AI clients (MCP)](mcp.md#decide-what-ai-clients-may-do).

### Agents

An autonomous AI agent gets its own service account of kind `agent`, one per agent, created with
[Connect an agent](ai-agents.md#connect-an-agent) under Settings › Security › AI access. On top of a
service account it has:

- **MCP only**: its tokens work on `/mcp`, `/mcp/readonly` and stdio, where the organization's MCP policy applies; the
  REST API refuses them with `403 agent_mcp_only`. Their scopes stay within the areas of the MCP ceiling (no
  `shares:manage`, `ingest:write` or IAM permissions);
- a **role of at most Analyst** (Viewer or Analyst), never Admin or Owner. The websites and apps it may read are not
  granted to the account but set on its token (`site_ids`, chosen in *Connect an agent*: all or selected ones), which
  narrows the role to them;
- a **supervisor**: an active member whose own role covers everything the agent's role grants (an Analyst agent needs an
  Analyst, Admin or Owner);
- an optional **group** label (e.g. `paperclip`), so an agent group is visible and revocable as a unit;
- optional **allowed networks** (`allowed_cidrs`): its tokens are rejected from any other address (`403
  network_not_allowed`), as seen through `ADNEK_TRUSTED_PROXIES`, and in local stdio mode, which has no address;
- **tokens of at most 90 days**. An owner or admin may choose *never expires* for an agent's token, whatever the
  organization's policy on non-expiring service tokens (which applies to the other service tokens); it needs a fresh
  sign-in, is audited (`token.created` with `never_expires`) and AI access shows such agents with a permanent warning
  until the token is revoked. Allowed networks are recommended for them;
- instead of a bearer token, optionally an **OAuth client** (`adkc_…` client ID with a registered public key or a
  client secret) that gets 15-minute access tokens with `grant_type=client_credentials` for `/mcp` or `/mcp/readonly`
  only; it has the same
  scopes, sites, restrictions, lifetime, networks and supervision as a token and is rotated or revoked under AI access
  ([OAuth client credentials](ai-agents.md#oauth-client-credentials-for-headless-agents)).

Agents and their tokens are created in a browser session with a fresh sign-in, like every service account; the creation is
audited with group, supervisor and networks.

Owners and admins change an agent's group, supervisor and allowed networks under AI access (*Edit…* on the agent, or
`PATCH /api/v1/orgs/{org_id}/service-accounts/{id}`), with a fresh sign-in and the same rules as on creation; an
empty list of networks allows any. Every other change of an agent (name, role, visitor data, enabling it) needs a fresh
sign-in too; only disabling it does not. Changes are audited as `service_account.updated`.

**An agent without a supervisor is suspended.** When its supervisor is removed from the organization, disabled, deleted,
or given a role that no longer covers the agent's, the agent's tokens are refused with `403 agent_unsupervised` (REST
and `/mcp`; `adnek mcp --stdio` stops with that error; its OAuth client gets `unauthorized_client`) until an owner or
admin assigns a new supervisor; AI access shows it as
*Suspended – no supervisor* with *Assign a supervisor…*. Enabling the supervisor again or giving back the role also
lifts it. Nothing is revoked: the tokens work again as soon as a supervisor answers for the agent. Removing a member lists
the agents they supervised (`unsupervised_agents` in the response) and the removal dialog offers to hand them to another
member first. Suspensions caused by a member change (removal, disabling, a new role, also through an SSO group
mapping) are audited once per agent, in the agent's organization, as `service_account.suspended` (with the reason
`member_removed`, `member_disabled` or `member_role_changed`); disabling a member suspends their agents in every
organization they belong to. When the change is undone (enabled again, role back) or a new supervisor is assigned, the
agent is audited as `service_account.resumed`. Agents created without a supervisor before supervisors were required
are suspended too.

## Single sign-on (OIDC and SAML)

Each organization can sign in through its own OpenID Connect or SAML 2.0 identity provider (Settings › Security › Single
sign-on, owners only). Requirements:

- **`ADNEK_SECRET_KEY`** (client secrets, SAML SP keys and the sign-in state are encrypted with it; without it the SSO endpoints answer
  503). Replacing the key without the [rotation procedure](configuration.md#rotating-the-secret-key) makes stored client secrets unreadable.
- **`ADNEK_BASE_URL`** is the public URL users see. The **redirect URI** to register at the IdP is
  `<ADNEK_BASE_URL>/api/v1/auth/sso/callback` (also shown in the pane, with a copy button). Sign-in starts at
  `/api/v1/auth/sso/start`; a reverse proxy that routes `/api/*` to adnek covers both.
- **Egress** from the api pods to the IdP (`https`, port 443): discovery (`/.well-known/openid-configuration`), JWKS
  and the token endpoint; for SAML only the IdP metadata URL (the browser carries everything else). An IdP on the
  internal network needs `ADNEK_SSO_PRIVATE_ISSUERS=true`.
- **Domains:** "Create accounts on first sign-in", account linking by email and "Require single sign-on" work only for
  email domains the org verified with a DNS TXT record `_adnek-challenge.<domain>` = `adnek-verification=<token>`.
  A verified domain belongs to one organization. An IdP account already linked to an adnek user signs in only while
  that user's email domain is still verified by the org: removing a domain, or switching the connection to another
  IdP, cannot keep reaching accounts outside the org's verified domains.
- **Linking existing accounts by email:** the first SSO sign-in links an existing adnek account with the same verified
  address only when that account has no second factor of its own, is no instance administrator and belongs to no other
  organization. Otherwise the person signs in with their password or passkey first and then starts single sign-on in
  the same browser, which links it (OIDC and SAML alike: the start remembers who was signed in). The IdP alone cannot
  take over an account that other organizations, its own second factor or instance administration protect.

What adnek requests and checks: Authorization Code flow with PKCE (S256), `state` (sealed cookie, 10 minutes) and
`nonce`; scopes `openid email profile` (+ `groups` when groups map to roles and the IdP advertises it). The ID token
must be signed by a key from the IdP's JWKS (cached, refetched on an unknown key id) and match issuer, audience
(client id), expiry and nonce; `email_verified` must be true (Entra ID: `xms_edov`). Groups are read from the ID
token claim you configure (default `groups`), not from userinfo. `amr`/`acr` evidence of a second factor counts as
two-step verification (see "Two-step verification and SSO" below).

| IdP | Issuer URL | Setup notes |
|---|---|---|
| **Microsoft Entra ID** | `https://login.microsoftonline.com/<tenant-id>/v2.0` | App registration › Authentication: Web platform, the redirect URI; Certificates & secrets: a client secret; Token configuration: optional claims `email` and `xms_edov` for the ID token, and "Add groups claim" (security groups; values are object ids, map those). Use the tenant id, not `common`/`organizations` (issuer mismatch). |
| **Google Workspace** | `https://accounts.google.com` | Google Cloud console › Credentials › OAuth client ID (Web application), the redirect URI; consent screen "Internal". Google sends no groups and no `amr`: use the default role and set roles in adnek. |
| **Okta** | `https://<org>.okta.com` (org server) or `https://<org>.okta.com/oauth2/default` | App integration: OIDC, Web application, grant type Authorization Code, sign-in redirect URI; for groups add a Groups claim (filter, e.g. "Starts with adnek-") to the ID token. |
| **Keycloak** | `https://<host>/realms/<realm>` | Client: OpenID Connect, Client authentication on, Standard flow, valid redirect URI; Client scopes › dedicated scope › mapper "Group Membership" (token claim name `groups`, full group path off, add to ID token). Internal hosts need `ADNEK_SSO_PRIVATE_ISSUERS=true`. |
| **Auth0** | `https://<tenant>.auth0.com/` (with the trailing slash) | Regular Web Application, allowed callback URL; groups/roles need an Action that adds a namespaced claim (e.g. `https://adnek/groups`), entered as the groups claim. |

Use **Test discovery** (reads the issuer and keys) and **Test sign-in** (a full round trip that checks client id,
secret and redirect URI without signing in) before you turn on **Require single sign-on**. Requiring SSO needs a
verified domain and at least one owner with a password or passkey: owners are never forced through SSO, so a broken
IdP cannot lock the organization out. Members' API tokens and MCP connections keep working only while their last SSO
sign-in to the org is at most 7 days old. Every configuration change, test, sign-in and failure is in the audit log
(`sso.*`, `domain.*`, `member.joined`, `member.role_changed`).

### AI clients through the identity provider (ID-JAG)

With an OIDC connection, an owner can turn on **Accept identity assertion grants (ID-JAG)** (fresh sign-in; audited as
`sso.id_jag_changed`). The identity provider then decides which AI clients members may use with adnek (Enterprise-Managed
Authorization, for example Okta Cross App Access): a client exchanges the member's sign-in at the identity provider for an
ID-JAG with audience `<ADNEK_BASE_URL>` (shown in the pane) and gets an MCP access token for that member at adnek's token
endpoint, without a consent screen. Only members whose IdP identity is linked by an earlier SSO sign-in are accepted;
the token gets at most the member's role and the organization's MCP ceiling, ends with the membership and is listed under
Connected apps and AI access. Each exchange counts as an SSO sign-in of the member, so with SSO required (an SSO
sign-in in the last 7 days) their MCP connections keep working while the identity provider keeps issuing ID-JAGs. The
ID-JAG's `amr` / `acr` count as two-step verification under the connection's two-step setting, as for a browser sign-in.
Details and the token request: [AI agents › ID-JAG](ai-agents.md#enterprise-managed-authorization-id-jag).

### SAML 2.0

Choose **SAML 2.0** as the protocol in the same pane (one connection per org: OIDC or SAML). Register at the IdP:

- **Entity ID / identifier:** `<ADNEK_BASE_URL>/api/v1/auth/sso/saml/<org-id>/metadata` (also the SP metadata URL;
  "Download" in the pane saves it as a file).
- **ACS / reply URL:** `<ADNEK_BASE_URL>/api/v1/auth/sso/saml/<org-id>/acs` (HTTP-POST).
- **NameID:** persistent (or the email address); transient NameIDs are refused. **Email** in an attribute (default
  names: `http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress`, `mail`, `email`; another name goes into
  "Email attribute"). **Groups** in the attribute named in "Groups attribute".
- **Sign the assertion** with SHA-256 (signing only the response is refused, SHA-1 is refused), **do not encrypt** it.

Then give adnek the IdP's **metadata URL** (fetched through the egress guard and refreshed daily, so certificate
rollovers need nothing; internal IdPs need `ADNEK_SSO_PRIVATE_ISSUERS=true`) or **upload the metadata file** (upload
again after a certificate rollover; the pane shows when the first signing certificate expires). Sign-ins start at
adnek (`Continue with SSO`); **IdP-initiated sign-in is not supported** (an unsolicited response is not bound to a
browser and enables login CSRF) — point an IdP app tile at `<ADNEK_BASE_URL>/login`. Turn on **Sign authentication
requests** only if the IdP demands signed requests: the SP metadata then carries a signing certificate (re-import it).

| IdP | Metadata URL | Setup notes |
|---|---|---|
| **Microsoft Entra ID** | Enterprise app › Single sign-on › "App Federation Metadata Url" | Enterprise application (non-gallery), SAML: Identifier = entity ID, Reply URL = ACS URL; Attributes & Claims: keep `emailaddress` (user.mail), add a group claim (security groups → object ids, map those; claim name `http://schemas.microsoft.com/ws/2008/06/identity/claims/groups`); signing option "Sign SAML assertion" (default) or "Sign SAML response and assertion", SHA-256. Entra sends `authnmethodsreferences` with `multipleauthn` after MFA, which counts as two-step evidence. |
| **ADFS** (2016+) | `https://<adfs-host>/FederationMetadata/2007-06/FederationMetadata.xml` | Relying party trust from the SP metadata URL (or file); claim rules: E-Mail-Addresses → `emailaddress`, a persistent NameID (e.g. "Transform an incoming claim" to Persistent Identifier), Token-Groups → Group; Advanced: SHA-256. After MFA ADFS sets the context `http://schemas.microsoft.com/claims/multipleauthn`. Internal hosts need `ADNEK_SSO_PRIVATE_ISSUERS=true`. |
| **Okta** | App › Sign On › "Metadata URL" | SAML 2.0 app: Single sign-on URL = ACS URL ("Use this for Recipient and Destination URL" on), Audience URI = entity ID, Name ID format Persistent or EmailAddress, attribute statement `email` → user.email, group attribute statement `groups` (filter e.g. "Starts with adnek-"). Okta reports `PasswordProtectedTransport` even after MFA: if Okta enforces MFA for the app, choose "The identity provider enforces two-step verification". |
| **Keycloak** | `https://<host>/realms/<realm>/protocol/saml/descriptor` | Client type SAML, Client ID = entity ID, Valid redirect URI / "Assertion Consumer Service POST Binding URL" = ACS URL; Sign assertions **on**, signature algorithm RSA_SHA256, Name ID format persistent (or email), mappers: User Property `email` → attribute `email`, Group list → `groups` (full path off). Keycloak requires signed requests by default ("Client signature required"): turn on **Sign authentication requests** and import the SP metadata, or switch that off. |

**Two-step verification and SSO.** Per connection the owner decides how sign-ins count against the org's "Require
two-step verification" (audited as `sso.mfa_trust_changed`): *count it when the IdP confirms it* (default; OIDC `amr`
such as `mfa`/`otp`/`hwk`/`swk`/`fido`, OIDC `acr` or SAML `AuthnContextClassRef` such as `…/claims/multipleauthn` or
`https://refeds.org/profile/mfa`, plus your own values in "More evidence values"), *the IdP enforces two-step
verification* (every sign-in counts; no adnek passkey/TOTP needed) or *require evidence from the IdP* (sign-ins
without it are rejected). The evidence is stored with the session and in the `sso.login` audit entry; the test
sign-in shows whether a sign-in would count. Step-up for sensitive actions always asks the IdP for a fresh sign-in.
An AI client you connect from such an SSO session (the consent screen) keeps the IdP's two-step verification for that
organization, as identity assertion grants do. Personal API tokens count only your own passkey or authenticator app:
in an organization that requires two-step verification you need one of them to create a personal token.
Removing your last passkey or authenticator app takes two-step verification away from all your open sessions at once.

## Permission matrix


`O` Owner, `A` Admin, `An` Analyst, `V` Viewer, `M` Member, `B` Billing, `SA`, `SAn`, `SV` Admin, Analyst, Viewer for a website or app.
✓ = granted, (v) = only with the visitor data add-on, – = no. Level `site` = one website, app or group. These permissions
held via an org role apply to all websites and apps of the org; via a role for a website or app only to that one. Column **OAuth** = may be granted to OAuth clients (MCP, third-party apps).

| Permission | Level | O | A | An | V | M | B | SA | SAn | SV | OAuth | Meaning |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `org:read` | org | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | – | – | – | ✓ | Org name, own role, own permissions |
| `org:manage` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Name, slug, defaults (timezone, retention bounds) |
| `org:delete` | org | ✓ | – | – | – | – | – | – | – | – | – | Delete org (step-up + typed confirmation) |
| `security:manage` | org | ✓ | – | – | – | – | – | – | – | – | – | MFA enforcement, session policy, SSO, domains, token policy |
| `members:read` | org | ✓ | ✓ | – | – | – | ✓ | – | – | – | – | Member list with roles |
| `members:manage` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Invite, change role, grants on websites and apps, remove (never above own role) |
| `members:invite` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Ask for an invitation over MCP (`invite_member`); a person with `members:manage` approves it in adnek, which then sends the email. Implied by `members:manage` |
| `service_accounts:manage` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Create service accounts and their tokens |
| `tokens:manage` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | See and revoke all tokens and OAuth grants of the org |
| `audit:read` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Audit log |
| `billing:read` | org | ✓ | ✓ | – | – | – | ✓ | – | – | – | – | Hosted service only: plan, usage, invoices |
| `billing:manage` | org | ✓ | – | – | – | – | ✓ | – | – | – | – | Hosted service only: plan, payment method |
| `ai:use` | org | ✓ | ✓ | ✓ | ✓ | ✓ | – | – | – | – | – | Reserved for the planned in-app assistant |
| `ai:configure` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Reserved: AI provider settings (planned) |
| `mcp:connect` | org | ✓ | ✓ | ✓ | ✓ | ✓ | – | – | – | – | – | Approve an MCP/OAuth client for oneself |
| `sites:create` | org | ✓ | ✓ | – | – | – | – | – | – | – | – | Create websites, apps and groups |
| `sites:read` | site | ✓ | ✓ | ✓ | ✓ | – | – | ✓ | ✓ | ✓ | ✓ | Name, domain, timezone, snippet |
| `sites:manage` | site | ✓ | ✓ | – | – | – | – | ✓ | – | – | – | Tracking settings, exclusions, retention within org bounds, visitor-log switch |
| `sites:delete` | site | ✓ | ✓ | – | – | – | – | – | – | – | – | Move a website, app or group to the trash and restore it within 30 days (also over MCP with `delete_site`, after an approval), or delete it and its data permanently (browser session, step-up + typed confirmation) |
| `stats:read` | site | ✓ | ✓ | ✓ | ✓ | – | – | ✓ | ✓ | ✓ | ✓ | Aggregated reports, query API, catalog, real-time counters, exports |
| `visits:read` | site | ✓ | ✓ | (v) | (v) | – | – | ✓ | (v) | (v) | ✓ | Visitor-level data: visits log, visitor and user profiles, live visitor feed, filters on visitor/user id. Over MCP (any credential) only if the organization's MCP scope ceiling includes it |
| `goals:write` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | ✓ | Goals |
| `funnels:write` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | ✓ | Funnels |
| `segments:write` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | ✓ | Shared segments (personal segments only need `stats:read`) |
| `dashboards:write` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | ✓ | Shared dashboards (members only) |
| `shares:manage` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | – | Public share links and embeddable widgets (unauthenticated URLs, so never via OAuth) |
| `annotations:write` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | ✓ | Annotations |
| `alerts:write` | site | ✓ | ✓ | ✓ | – | – | – | ✓ | ✓ | – | – | Alerts, scheduled reports (they send data out by email/webhook) |
| `ingest:write` | site | ✓ | ✓ | – | – | – | – | ✓ | – | – | – | Server-side tracking: [`/api/v1/ingest/events`](tracking/server-side.md#credentials) with visitor overrides, batches of 50 |
| `privacy:gdpr` | site | ✓ | ✓ | – | – | – | – | – | – | – | – | Find, export, delete data subjects (delete needs step-up) |
| `embed:mint` | site | ✓ | ✓ | – | – | – | – | ✓ | – | – | – | Mint embed tokens for the [embed profiles](mcp-embed.md) of the website or app; service tokens only |

**Personal objects** (personal segments, personal dashboards, own tokens, own sessions, own OAuth grants) need no permission
beyond `stats:read` on the website or app (or nothing, for account settings). Only their creator sees and edits them.

**Hierarchy rules for `members:manage`:** an actor can assign roles up to their own; only owners can create, demote or remove owners;
Admins cannot change Owners. Changing an owner, or one's own role, needs a fresh confirmation and notifies all owners by email.


# Install with GitOps (Argo CD, Flux)

The Helm chart ([Kubernetes (Helm)](kubernetes-helm.md)) renders with a plain `helm template`, so Argo CD, Flux and
similar tools can deploy it from a Git repository. Three things work differently from `helm install`: the order in
which the migration Job, the Secret and the datastores appear, where the credentials come from, and the chart's
checks that read the cluster. This page covers those; everything else (values, topologies, NetworkPolicies, backups)
is in the Helm guide.

> **Names used in this guide:** admin host `analytics.example.com` (UI, API, MCP; you sign in here), website
> `www.example.org`, its first-party tracking host `analytics.example.org`, namespace `adnek`. Replace them with
> your own.

## What changes under GitOps

- **The migration Job runs as a hook.** The chart runs `adnek migrate` in a Job with the Helm hooks
  `pre-install,pre-upgrade` (`migrations.hook: helm`, the default). Argo CD maps both to its **PreSync** phase: the
  Job runs before every other resource of the same Application, and on **every** sync, not only on install and
  upgrade. Re-runs are harmless (migrations are idempotent and serialised with a Postgres advisory lock, a no-op takes
  seconds), but a long ClickHouse backfill in a new release holds up the sync until it is done. With
  `migrations.hook: argocd` it runs inside the Sync phase instead ([below](#migration-ordering-inside-one-application)).
- **The first sync can deadlock.** If the Secret with the connection URLs (e.g. a SealedSecret), the CloudNativePG
  `Cluster` or ClickHouse sit in the same Application as the chart, they belong to the Sync phase and do not exist yet
  when the PreSync Job starts. Its pod waits in `CreateContainerConfigError` until `migrations.activeDeadlineSeconds`
  (600 s) and the sync fails. Put them into earlier Applications (below).
- **No `lookup`.** Argo CD renders with `helm template`, which cannot read the cluster. The checks that read
  `secrets.existingSecret` at install time (a NATS URL for `mode: split` or `mode: all` without the embedded queue, a
  Valkey URL for more than one worker pod) are skipped; the checks on the values themselves still run. Check the keys
  of your Secret against the list below yourself. Flux runs a real `helm install`/`upgrade`, so the checks run there.
- **Credentials from your own Secret.** Set `secrets.existingSecret`; the chart then renders no Secret of its own, and
  nothing secret lands in Git.

## The Secret

One Secret in the release's namespace, every key an environment variable of every adnek pod and of the migration Job:

| Key | When |
|---|---|
| `ADNEK_POSTGRES_URL`, `ADNEK_CLICKHOUSE_URL` | always |
| `ADNEK_SECRET_KEY` | always in production ([what is off without it](../configuration.md#without-a-secret-key)) |
| `ADNEK_NATS_URL` | `mode: split`, or `mode: all` with `all.embeddedNATS: false` |
| `ADNEK_VALKEY_URL` | more than one worker pod (`mode: split`, or `mode: all` with 2+ replicas) |
| `ADNEK_CLICKHOUSE_READ_URL` | optional: [read-only ClickHouse user](../configuration.md#read-only-clickhouse-user) |
| `ADNEK_ADMIN_PASSWORD` | optional: [headless first administrator](#first-administrator-and-website-without-kubectl-exec) |
| `ADNEK_SMTP_PASSWORD`, `ADNEK_PSEUDONYM_KEY`, `ADNEK_SECRET_KEY_PREVIOUS` | optional ([Configuration](../configuration.md#environment-reference)) |
| `ADNEK_RECORDINGS_S3_ACCESS_KEY`, `ADNEK_RECORDINGS_S3_SECRET_KEY` | with an S3 bucket for [session recordings](../tracking/recordings.md) |

With Sealed Secrets, seal it once from a workstation and commit only the sealed file:

```sh
kubectl create secret generic adnek-env -n adnek --dry-run=client -o yaml \
  --from-literal=ADNEK_POSTGRES_URL='postgres://adnek:<password>@adnek-pg-rw:5432/adnek?sslmode=require' \
  --from-literal=ADNEK_CLICKHOUSE_URL='clickhouse://adnek:<password>@clickhouse:9000/adnek' \
  --from-literal=ADNEK_SECRET_KEY="$(openssl rand -base64 32)" \
  | kubeseal -o yaml > adnek-env.sealedsecret.yaml
```

Keep a copy of `ADNEK_SECRET_KEY` outside the cluster: without it, the sealed data cannot be recreated and encrypted
fields (two-factor, SSO and channel secrets) cannot be read again. External Secrets or Vault work the same way, as
long as the resulting Secret is named in `secrets.existingSecret`.

## Argo CD

Split the install into Applications and order them with sync waves (in an app-of-apps, or as an `ApplicationSet`):

| Wave | Application | Contents | Sync options |
|---|---|---|---|
| 0 | `adnek-base` | Namespace, the SealedSecret, your NetworkPolicies | |
| 1 | `adnek-datastores` | CloudNativePG `Cluster`, ClickHouse ([hardened manifest](../../deploy/k8s/hardened/clickhouse.yaml)), NATS and Valkey if used | `SkipDryRunOnMissingResource=true` (the operators' CRDs) |
| 2 | `adnek` | The chart | |

Give every Application a `retry`, so a wave that starts before the previous one is ready (an operator still creating
the database, ClickHouse still starting) succeeds on a later attempt instead of failing:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: adnek
  namespace: argocd
  annotations: { argocd.argoproj.io/sync-wave: "2" }
spec:
  project: default
  destination: { server: https://kubernetes.default.svc, namespace: adnek }
  source:
    repoURL: ghcr.io/adnek-com/charts      # OCI: declare it as a Helm repository with enableOCI: "true"
    chart: adnek
    targetRevision: 0.0.2
    helm:
      valuesObject:
        mode: all
        secrets: { create: false, existingSecret: adnek-env }
        migrations: { hook: argocd }      # Sync hook in wave -1 instead of PreSync (below)
        config:
          ADNEK_BASE_URL: https://analytics.example.com
          ADNEK_ADMIN_EMAIL: you@example.com
        ingress: { enabled: true, className: traefik, host: analytics.example.com }
  syncPolicy:
    automated: { prune: true, selfHeal: true }
    retry: { limit: 10, backoff: { duration: 30s, factor: 2, maxDuration: 10m } }
```

The migration Job of `adnek` then runs only once the Secret and the databases of the earlier waves exist.
Argo CD waits for an Application in a lower wave to be healthy only if it has a health check for `Application`
resources (the `resource.customizations.health.argoproj.io_Application` entry in `argocd-cm`); without it the
`retry` above covers the gap.

**Protect the data.** Annotate the database resources with `argocd.argoproj.io/sync-options: Delete=false,Prune=false`
(the hardened ClickHouse manifest already has it; add it to the CloudNativePG `Cluster`), so deleting or renaming an
Application never deletes a database. The hardened ClickHouse StatefulSet also keeps its PVC when the StatefulSet
itself is deleted (`persistentVolumeClaimRetentionPolicy: Retain`).

### Migration ordering inside one Application

`migrations.hook: argocd` renders the migration Job as an Argo CD Sync hook (`argocd.argoproj.io/hook: Sync`,
`sync-wave: "-1"`, `hook-delete-policy: BeforeHookCreation,HookSucceeded`). It runs inside the Sync phase, after the
resources of lower waves and before the Deployments (wave 0), and again on every sync. The chart puts what the Job
needs in wave `-2`: its own Secret (with `secrets.create`) and, with `networkPolicy.egress.enabled`, the Job's
NetworkPolicy. Put your own Secret there too when it lives in the same Application:

```yaml
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: adnek-env
  namespace: adnek
  annotations: { argocd.argoproj.io/sync-wave: "-2" }
```

Argo CD waits for a wave to be healthy before the next one; its built-in SealedSecret health check reports healthy
once the controller has created the Secret, so the Job finds it. (Annotating the SealedSecret as a PreSync hook does
not help reliably: the controller creates the real Secret asynchronously, after the hook resource is applied.)
Keep the datastores in an earlier Application as above, unless Argo CD has health checks for their resources. To
push the Deployments to a later wave, set `deploymentAnnotations: { argocd.argoproj.io/sync-wave: "1" }`.

**Other tools** (`helm template | kubectl apply`, Kustomize, tools without Helm or Argo CD hooks):
`migrations.hook: none` renders a plain Job without hook annotations. Its name carries a hash of its spec
(`<release>-migrate-1a2b3c4d`), so a new image or Job setting renders a new Job instead of failing on the immutable
spec of the old one; prune the old Jobs with your tool. Nothing orders it: apply it before the Deployments, or let
the pods that start first restart until the schema is there. Do not combine it with
`migrations.ttlSecondsAfterFinished` under a tool that re-creates missing resources, or the Job runs again after
every cleanup.

**Pinning.** Pin `targetRevision` to a release; for rolling builds and digests see
[Rolling builds](../../deploy/README.md#rolling-builds-latest-and-develop).

## Flux

Flux's helm-controller runs a real `helm install`/`helm upgrade`, so the hook Job runs before the Deployments as with
Helm itself and the `lookup` checks run. Order the datastores with Kustomization dependencies:

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata: { name: adnek, namespace: adnek }
spec:
  interval: 1h
  url: oci://ghcr.io/adnek-com/charts/adnek
  ref: { tag: 0.0.2 }
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: { name: adnek, namespace: adnek }
spec:
  interval: 1h
  timeout: 15m                       # covers the migration Job (up to migrations.activeDeadlineSeconds)
  chartRef: { kind: OCIRepository, name: adnek }
  install: { remediation: { retries: 3 } }
  upgrade: { remediation: { retries: 3 } }
  values:
    mode: all
    secrets: { existingSecret: adnek-env }
    config: { ADNEK_BASE_URL: https://analytics.example.com }
```

Put the HelmRelease into a Flux `Kustomization` with `dependsOn` the Kustomization that holds the SealedSecret and the
datastores (with `wait: true` on that one), so the release is installed only once they are ready.

## First administrator and website without `kubectl exec`

The [k3s guide](k3s.md#7-first-administrator-and-website) runs `adnek bootstrap` in the pod, which many GitOps setups do
not allow. Two ways without it for the administrator:

- **Headless:** set `config.ADNEK_ADMIN_EMAIL` (and `config.ADNEK_ADMIN_ORG`, default `Default`) in the values and the
  key `ADNEK_ADMIN_PASSWORD` in the Secret. adnek creates that administrator and organization at start while no user
  exists, and ignores the settings once one does; remove the password from the Secret after the first sign-in.
- **Setup link:** without `ADNEK_ADMIN_EMAIL`, adnek logs a one-time setup URL at every start while no user exists
  (`kubectl logs` of an api or `all` pod, look for `no user exists yet`); a wizard creates the administrator, the
  organization and the first website. Each start replaces the URLs of earlier starts; a URL works for 24 hours.

The first website can come from the values too, so nothing needs a click or an exec:

```yaml
config:
  ADNEK_ADMIN_EMAIL: you@example.com
  ADNEK_ADMIN_ORG: Example
  ADNEK_BOOTSTRAP_SITE_DOMAIN: www.example.com
  ADNEK_BOOTSTRAP_SITE_NAME: Website                  # default: the domain
  ADNEK_BOOTSTRAP_SITE_TRACKING_HOST: t.example.com   # optional first-party tracking host
  ADNEK_BOOTSTRAP_SITE_ALLOWED_HOSTS: app.example.com,timer.example.com
  ADNEK_BOOTSTRAP_SITE_TIMEZONE: Europe/Berlin        # default UTC
  ADNEK_BOOTSTRAP_SITE_CURRENCY: EUR                  # default EUR
```

At start, after the administrator, adnek creates that website with the default features and privacy settings, plus
the allowed hosts, while the instance has exactly one organization and it has no website or app, also none in the
trash. Without any organization (setup link, nothing claimed yet) it creates one named `ADNEK_ADMIN_ORG` (default
`Default`), and the first administrator becomes its owner. Pods starting together wait for each other on a Postgres
advisory lock, so the website is created once. Afterwards the settings change nothing: renaming the website, changing
its tracking host or allowed hosts in the UI sticks. The variables seed, they do not reconcile; with more than one
organization they are ignored. Invalid values (an unknown time zone, a tracking host that is not on the website's
domain or is adnek's own host) stop the start with an error that names the variable. The audit log records
`site.created` with the actor `ADNEK_BOOTSTRAP_SITE_DOMAIN`. Copy the tracking snippet from the website's settings after
signing in.

## What has been verified

`make helm-lint` renders the chart with `helm template` for every values file in `ci/`, including a GitOps-style one
(credentials only from an existing Secret, `migrations.hook: argocd`), and checks the hook annotations of `argocd`
and `none`. Not verified yet in adnek's own tests: an Argo CD or Flux sync from an
empty cluster with the layout above, and the Application health check.

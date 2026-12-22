# Upgrading and backup

Back up before every upgrade, and test restores regularly. The commands below are for the
[Docker Compose stack](install/docker-compose-vps.md). The other guides have their own backup sections:
[Coolify](install/coolify.md#backups), [Dokploy](install/dokploy.md#backups), [k3s](install/k3s.md#8-backups),
[Helm](install/kubernetes-helm.md#backups-and-restore-on-kubernetes).

**Contents:** [Backups and restore](#backups-and-restore) · [Upgrades](#upgrades) · [Release channels](#release-channels)

## Backups and restore

Three stores, three methods. Run backups daily from cron and copy the files off the host (object storage, another
machine). `dc` is the alias from the
[compose guide](install/docker-compose-vps.md#production-setup):
`alias dc='docker compose -f docker-compose.yml -f docker-compose.prod.yml'`.

| Store | Holds | Loss means |
|---|---|---|
| Postgres | orgs, websites and apps, users, tokens, goals, settings, daily salts | Configuration and accounts |
| ClickHouse | all events | Analytics history |
| `adnek-data` volume | NATS JetStream backlog (events accepted but not yet written) | Seconds of events; not worth backing up |
| `.env` (`ADNEK_SECRET_KEY`!) | secrets | Encrypted IAM fields become unreadable |

### Postgres

```sh
# backup (custom format, compressed, consistent snapshot while running)
dc exec -T postgres pg_dump -U adnek -d adnek -Fc > adnek-pg-$(date +%F).dump

# restore: stop adnek, replace the database with an empty one, load the dump
dc stop adnek
dc exec -T postgres dropdb -U adnek --force adnek
dc exec -T postgres createdb -U adnek adnek
dc exec -T postgres pg_restore -U adnek -d adnek --no-owner < adnek-pg-2026-12-10.dump
dc start adnek
```

Restore into an empty database as above; `pg_restore --clean` into the live one fails on the partitioned
`audit_events` table.

### ClickHouse

`clickhouse-backup.xml` defines a `backups` disk at `/var/lib/clickhouse/backups/` inside the ClickHouse volume.

```sh
# backup: a consistent snapshot of the adnek database as one archive
name=adnek-ch-$(date +%F).zip
dc exec -T clickhouse sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\"   --query \"BACKUP DATABASE adnek TO Disk('backups', '$name')\""
dc cp clickhouse:/var/lib/clickhouse/backups/$name .     # copy it off the host, then free the space:
dc exec -T clickhouse rm /var/lib/clickhouse/backups/$name

# restore (adnek stopped, so nothing writes while the database is replaced)
name=adnek-ch-2026-12-10.zip
dc stop adnek
dc cp $name clickhouse:/var/lib/clickhouse/backups/
dc exec -T clickhouse chown clickhouse:clickhouse /var/lib/clickhouse/backups/$name
dc exec -T clickhouse sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --multiquery   --query \"DROP DATABASE IF EXISTS adnek SYNC; RESTORE DATABASE adnek FROM Disk('backups', '$name')\""
dc start adnek
```

Large installs: back up straight to S3 instead of the local disk (no config file needed), and use incremental
backups with `SETTINGS base_backup = …`:

```sql
BACKUP DATABASE adnek TO S3('https://s3.eu-central-1.amazonaws.com/my-bucket/adnek/2026-12-10', '<key id>', '<secret>');
RESTORE DATABASE adnek FROM S3('https://s3.eu-central-1.amazonaws.com/my-bucket/adnek/2026-12-10', '<key id>', '<secret>');
```

[clickhouse-backup](https://github.com/Altinity/clickhouse-backup) works too if you already use it.

**Test restores**, e.g. monthly into a throwaway project (`docker compose -p adnek-restoretest …`) and compare
`SELECT count() FROM adnek.events` and the list of websites and apps. The commands above were run end to end against a test stack
([what has been verified](install/docker-compose-vps.md#what-has-been-verified)).

## Upgrades

adnek follows SemVer ([deploy/README.md › Versioning](../deploy/README.md#versioning)). Before 1.0 any release may
contain breaking changes. Read the release notes in the [CHANGELOG](../CHANGELOG.md) and
[back up](#backups-and-restore) before every upgrade.

**Docker Compose:**

```sh
sed -i 's/^ADNEK_VERSION=.*/ADNEK_VERSION=0.0.2/' .env
dc pull adnek
dc run --rm adnek migrate         # migrations in the foreground; the old container keeps serving meanwhile
dc up -d --wait
dc logs --since 5m adnek | grep -i -E 'migrat|error'
```

Running `migrate` first shows the migration progress and keeps the old version answering while a long ClickHouse
backfill runs. Without it, migrations run when adnek starts (`ADNEK_MIGRATE_ON_START=true`, Postgres first, then
ClickHouse), and the container reports healthy only once they are done. The healthcheck allows a 10-minute start
period; do not restart the container in the middle. If you downloaded the compose files, download them again from the
new tag and compare them with yours. When the release changes `clickhouse-reader.xml`, restart ClickHouse after adnek
is up (`dc restart clickhouse`), never before ([Row policies](configuration.md#row-policies)).

**Other paths:**

| Path | How |
|---|---|
| Coolify | Set `ADNEK_VERSION` and **Redeploy**; on the `develop` channel **Redeploy** pulls the newest build ([Coolify › Updates](install/coolify.md#updates)) |
| Dokploy | Change `ADNEK_VERSION` in the Environment tab and **Deploy** ([Dokploy › Updates](install/dokploy.md#updates)) |
| k3s, Helm | `helm upgrade … --version <new version>` ([k3s › Upgrades](install/k3s.md#upgrades)) |

With Helm, migrations run in a `pre-install,pre-upgrade` hook Job (`adnek migrate`), and pods start with
`ADNEK_MIGRATE_ON_START=false`. If the Job fails, `helm upgrade` fails and the old pods keep running. Argo CD and other
GitOps tools: `migrations.hook` ([GitOps](install/gitops.md)).

**Bound sealed values (upgrading past 0.0.2).** New versions seal secrets (TOTP, SSO, notification channels, export
buckets) in a format older versions cannot open ([Rotating the secret key](configuration.md#rotating-the-secret-key)).
With several replicas, finish the rollout quickly or use a recreate strategy, so old replicas do not fail sign-ins or
deliveries on values new ones wrote. Do not roll back past this upgrade once such values exist; restore the backup
instead.

**Migrations.** Concurrent migrators are safe: Postgres migrations take a session lock and ClickHouse migrations a
Postgres advisory lock, so a second process waits instead of running a backfill twice. Migrations are forward-only:
to go back to an older version, restore the backups taken before the upgrade. From 1.0 on, patch releases contain no
migrations, so going back within a minor version needs no restore. Before 1.0 any release may contain migrations.

## Release channels

| Channel | Image | Helm chart | Use it for |
|---|---|---|---|
| Release | `ghcr.io/adnek-com/adnek:0.0.2` | `oci://ghcr.io/adnek-com/charts/adnek --version 0.0.2` | Production. Pin the exact version. |
| `develop` | `ghcr.io/adnek-com/adnek:develop` | `--version 0.0.0-develop` | Test instances that want changes before the next release |
| `main` | `ghcr.io/adnek-com/adnek:latest` | `--version 0.0.0-latest` | Test instances that follow `main` |

`latest` is not a release: it follows the `main` branch. Rolling builds (`develop`, `latest`) pass CI but have no
release notes and may contain migrations that a later release changes. Run them only on instances whose data you can
lose or restore. Each rolling build also has an immutable tag (`develop-<commit>`, `main-<commit>`) and chart version
for pinning. Signatures, retention and pinning by digest:
[deploy/README.md › Rolling builds](../deploy/README.md#rolling-builds-latest-and-develop).

# Upgrading and backup

Back up before every upgrade, and test restores regularly. The commands below are for the
[Docker Compose stack](install/docker-compose-vps.md); Kubernetes has its own section
([Helm guide › Backups and restore on Kubernetes](install/kubernetes-helm.md#backups-and-restore-on-kubernetes)).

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
contain breaking changes. Read the release notes in the [CHANGELOG](../CHANGELOG.md), [back up](#backups-and-restore), then:

```sh
sed -i 's/^ADNEK_VERSION=.*/ADNEK_VERSION=0.0.2/' .env
dc pull adnek
dc run --rm adnek migrate         # migrations in the foreground; the old container keeps serving meanwhile
dc up -d --wait
dc logs --since 5m adnek | grep -i -E 'migrat|error'
```

Running `migrate` first shows the migration progress and keeps the old version answering while a long ClickHouse
backfill runs. Without it, migrations run when adnek starts (`ADNEK_MIGRATE_ON_START=true`, Postgres first, then
ClickHouse) and the container only reports healthy once they are done (the healthcheck allows a 10-minute start
period; do not restart it in the middle). Concurrent migrators are safe: Postgres migrations take a session lock,
ClickHouse migrations a Postgres advisory lock, so a second process waits instead of running a backfill twice. Migrations are forward-only: to roll back to an older
version, restore the backups taken before the upgrade. From 1.0 on, patch releases contain no migrations, so
downgrading within a minor version series needs no restore; before 1.0 any release may contain migrations.

With Helm, migrations run as a `pre-install,pre-upgrade` hook Job (`adnek migrate`) and pods start with
`ADNEK_MIGRATE_ON_START=false`; `helm upgrade` fails and leaves the old pods running if the Job fails. Argo CD and
other GitOps tools: `migrations.hook` ([GitOps](install/gitops.md)).

On Kubernetes see also [Helm guide](install/kubernetes-helm.md).

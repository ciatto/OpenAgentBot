#!/bin/sh
# Run with sh scripts/test-migrate-nano.sh and PostgreSQL 19 binaries in PATH.
# Local disposable clusters only. Ignore application, service and connection settings.
set -eu
umask 077
cd "$(dirname "$0")/.."
root=$(mktemp -d /tmp/agentbot-nano.XXXXXXXX)
cleanup() {
    for d in "$root/a" "$root/b"; do
        if [ -f "$d/db/postmaster.pid" ]; then
            pg_ctl -D "$d/db" -m fast -w stop >/dev/null || return 1
        fi
    done
    rm -rf -- "$root"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
sql() (
    host=$1
    role=$2
    shift 2
    env -i PATH="$PATH" HOME="$root" LC_ALL=C psql -XqAtw -v ON_ERROR_STOP=1 \
        -h "$root/$host" -p 5432 -U "$role" -d postgres "$@"
)
# The suffix hash and the real schema must still match the migration.
sed '/^-- Compact Nano artifacts only/,$d' cmd/bot/schema.sql > "$root/base.sql"
test -s "$root/base.sql"
sed -n '/^-- Compact Nano artifacts only/,$p' cmd/bot/schema.sql > "$root/nano.sql"
test -s "$root/nano.sql"
sed -n '/^ ddl text := /,/^\$ddl\$;$/p' scripts/migrate-nano.psql | sed '1d;$d' > "$root/embedded.sql"
cmp "$root/embedded.sql" "$root/nano.sql"

for host in a b; do
    d="$root/$host"
    mkdir "$d"
    initdb -D "$d/db" -U fixture -A trust --locale=C -E UTF8 >/dev/null
    pg_ctl -D "$d/db" -l "$d/log" -o "-k $d -h '' -p 5432" -w start >/dev/null
    sql "$host" fixture -f "$root/base.sql" >/dev/null
    sql "$host" fixture <<'SQL'
CREATE ROLE migrator LOGIN;
CREATE ROLE runtime LOGIN;
GRANT CREATE ON SCHEMA public TO migrator;
GRANT REFERENCES ON bot_workspaces,bot_runners TO migrator;
GRANT SELECT ON bot_workspaces,bot_runners TO runtime;
INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject)
VALUES('sentinel','org','app','owner');
SQL
done

cluster=$(sql a fixture -c 'SELECT system_identifier FROM pg_control_system()')
oid=$(sql a fixture -c "SELECT oid FROM pg_database WHERE datname=current_database()")
test "$cluster" != "$(sql b fixture -c 'SELECT system_identifier FROM pg_control_system()')"
test "$oid" = "$(sql b fixture -c "SELECT oid FROM pg_database WHERE datname=current_database()")"
migrate() (
    dest=$1
    shift
    sql "$dest" migrator -v expected_db=postgres -v expected_owner=migrator -v runtime_role=runtime \
        -v expected_cluster="$cluster" -v expected_db_oid="$oid" -v expected_endpoint=unix \
        "$@" -f scripts/migrate-nano.psql >/dev/null
)
reject() (
    reason=$1
    dest=$2
    shift 2
    if migrate "$dest" -v apply=on "$@" 2>"$root/error"; then
        echo "unexpected success: $reason" >&2
        exit 1
    fi
    grep -Fq "$reason" "$root/error" || { cat "$root/error" >&2; exit 1; }
)
empty() {
    test "$(sql "$1" fixture -c "SELECT count(*) FROM pg_class WHERE relname LIKE 'bot_nano_%'")" = 0
}
reject 'Unexpected PostgreSQL cluster' b
empty b
reject 'Unexpected PostgreSQL cluster' a -v expected_db_oid=0
reject 'Unexpected PostgreSQL cluster' a -v expected_endpoint=127.0.0.1:5432
reject 'Unexpected PostgreSQL cluster' a -v expected_cluster=
reject 'Unexpected database' a -v expected_db=wrong
reject 'Incompatible AgentBot baseline' a -v runtime_role=migrator
empty a
migrate a
empty a
# Inject a forbidden default after the ledger check so that all DDL must roll back.
sql a fixture -c 'ALTER DEFAULT PRIVILEGES FOR ROLE migrator GRANT UPDATE ON SEQUENCES TO runtime'
reject 'Unexpected Nano runtime grants' a
empty a
sql a fixture -c 'ALTER DEFAULT PRIVILEGES FOR ROLE migrator REVOKE UPDATE ON SEQUENCES FROM runtime'
migrate a -v apply=on
receipt=$(sql a fixture -c 'SELECT row_to_json(m) FROM bot_nano_migrations m')
test -n "$receipt"
migrate a -v apply=on
test "$receipt" = "$(sql a fixture -c 'SELECT row_to_json(m) FROM bot_nano_migrations m')"
test "$(sql a runtime -c "SELECT count(*) FROM bot_workspaces WHERE id='sentinel'")" = 1
sql a fixture -c 'REVOKE USAGE ON SEQUENCE bot_nano_versions_revision_seq FROM runtime'
reject 'Unexpected Nano runtime grants' a
sql a fixture -c 'GRANT USAGE ON SEQUENCE bot_nano_versions_revision_seq TO runtime'
sql a fixture -c 'DROP INDEX bot_nano_queue'
reject 'Nano schema drift' a
echo 'PASS Nano migration target, rollback, repeatability, grants and schema drift'

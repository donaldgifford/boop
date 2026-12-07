#!/bin/sh
# Runs store-setup.sql as the instance's admin (IMPL-0008).
#
# libpq reads the connection from PGHOST, PGPORT, PGDATABASE (the admin
# database), PGUSER, PGPASSWORD and PGSSLMODE. The SQL reads the SETUP_*
# variables itself with \getenv, so no password is ever in an argument
# list or a shell string. Nothing here prints a variable's value: no
# `set -x`, and `${VAR:?}` names the variable only.
set -eu

: "${PGHOST:?}" "${PGUSER:?}" "${PGPASSWORD:?}"
: "${SETUP_DATABASE:?}"
: "${SETUP_OWNER_PASSWORD:?}" "${SETUP_WORKER_PASSWORD:?}"
: "${SETUP_INGEST_PASSWORD:?}" "${SETUP_RO_PASSWORD:?}"

# Unset is empty: \getenv leaves the psql variable undefined otherwise.
export SETUP_WORKER_STATEMENT_TIMEOUT="${SETUP_WORKER_STATEMENT_TIMEOUT:-}"
export SETUP_INGEST_STATEMENT_TIMEOUT="${SETUP_INGEST_STATEMENT_TIMEOUT:-}"
export SETUP_RO_STATEMENT_TIMEOUT="${SETUP_RO_STATEMENT_TIMEOUT:-}"

# Each role Secret carries the username it was made for. A Secret wired
# to the wrong role would set that role's password to another's, so
# check before any SQL runs (IMPL-0008 OQ7).
check_username() {
    if [ "$2" != "$3" ]; then
        echo "store-setup: the ${1} role's Secret is for another username; expected ${3}" >&2
        exit 1
    fi
}
check_username owner "${SETUP_OWNER_USERNAME:?}" boopd_owner
check_username worker "${SETUP_WORKER_USERNAME:?}" boopd_worker
check_username ingest "${SETUP_INGEST_USERNAME:?}" boopd_ingest
check_username ro "${SETUP_RO_USERNAME:?}" boopd_ro

# boopd-scan's roles, with security.enabled (IMPL-0007 9.10).
export SETUP_SECURITY="${SETUP_SECURITY:-}"
if [ -n "${SETUP_SECURITY}" ]; then
    : "${SETUP_SCAN_PASSWORD:?}" "${SETUP_IMPORT_PASSWORD:?}"
    check_username scan "${SETUP_SCAN_USERNAME:?}" boopd_scan
    check_username import "${SETUP_IMPORT_USERNAME:?}" boopd_import
else
    export SETUP_SCAN_PASSWORD="" SETUP_IMPORT_PASSWORD=""
fi

# Wait for the server to accept connections; pg_isready needs no login.
deadline="${SETUP_WAIT_TIMEOUT_SECONDS:-120}"
waited=0
until pg_isready --quiet; do
    if [ "${waited}" -ge "${deadline}" ]; then
        echo "store-setup: ${PGHOST} did not accept connections within ${deadline}s" >&2
        exit 1
    fi
    sleep 2
    waited=$((waited + 2))
done

exec psql --no-psqlrc --no-password --set ON_ERROR_STOP=1 \
    --file "$(dirname "$0")/store-setup.sql"

-- The store's database and roles on an external Postgres (IMPL-0008).
--
-- Run by store-setup.sh as the instance's admin: on RDS the master user,
-- a member of rds_superuser with CREATEROLE and CREATEDB and not a
-- superuser. Every statement is safe to run again.
--
-- Inputs come from the environment with \getenv, so no value is in the
-- file, in psql's arguments or in a shell string. psql does not expand
-- :'name' inside a dollar-quoted body, so the DO blocks use only the
-- fixed role names and everything variable is a top-level statement.

\set ON_ERROR_STOP on
\set QUIET on

\getenv dbname SETUP_DATABASE
\getenv owner_password SETUP_OWNER_PASSWORD
\getenv worker_password SETUP_WORKER_PASSWORD
\getenv ingest_password SETUP_INGEST_PASSWORD
\getenv ro_password SETUP_RO_PASSWORD
\getenv worker_timeout SETUP_WORKER_STATEMENT_TIMEOUT
\getenv ingest_timeout SETUP_INGEST_STATEMENT_TIMEOUT
\getenv ro_timeout SETUP_RO_STATEMENT_TIMEOUT
\getenv security SETUP_SECURITY
\getenv scan_password SETUP_SCAN_PASSWORD
\getenv import_password SETUP_IMPORT_PASSWORD

-- GRANT ... WITH SET is PostgreSQL 16 syntax, and the ownership step
-- below relies on that release's CREATEROLE rules. Say so before
-- anything changes, rather than fail halfway on an older server.
DO $$
BEGIN
    IF current_setting('server_version_num')::int < 160000 THEN
        RAISE EXCEPTION 'the store setup needs PostgreSQL 16 or later; this server is %',
            current_setting('server_version');
    END IF;
END;
$$;

-- ALTER ROLE ... PASSWORD carries the password in the statement, so an
-- instance with log_statement at ddl or all would log it. Turn statement
-- logging off for this session where the admin may; elsewhere carry on
-- (IMPL-0008 OQ6).
DO $$
BEGIN
    PERFORM set_config('log_statement', 'none', false);
EXCEPTION WHEN insufficient_privilege THEN
    RAISE NOTICE 'log_statement not changed: %', SQLERRM;
END;
$$;

-- The roles. Their names are fixed by the migrations' grants
-- (0003_grants.sql). None may create roles or databases; a superuser of
-- one of these names is refused rather than used.
DO $$
DECLARE
    r text;
BEGIN
    FOREACH r IN ARRAY ARRAY['boopd_owner', 'boopd_worker', 'boopd_ingest', 'boopd_ro'] LOOP
        IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = r) THEN
            EXECUTE format('CREATE ROLE %I LOGIN', r);
        END IF;
        IF (SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = r) THEN
            RAISE EXCEPTION 'role % is a superuser; the store''s roles must not be', r;
        END IF;
        EXECUTE format('ALTER ROLE %I LOGIN NOCREATEROLE NOCREATEDB', r);
    END LOOP;
END;
$$;

-- Passwords, on every run, so a rotated Secret takes effect.
ALTER ROLE boopd_owner PASSWORD :'owner_password';
ALTER ROLE boopd_worker PASSWORD :'worker_password';
ALTER ROLE boopd_ingest PASSWORD :'ingest_password';
ALTER ROLE boopd_ro PASSWORD :'ro_password';

-- boopd-scan's roles, with security on (IMPL-0007 9.10): the same
-- checks and passwords. Their grants come from the migrations, which
-- apply them whenever the roles exist (grant_scan_roles).
SELECT :'security' <> '' AS has_security
\gset

\if :has_security
DO $$
DECLARE
    r text;
BEGIN
    FOREACH r IN ARRAY ARRAY['boopd_scan', 'boopd_import'] LOOP
        IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = r) THEN
            EXECUTE format('CREATE ROLE %I LOGIN', r);
        END IF;
        IF (SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = r) THEN
            RAISE EXCEPTION 'role % is a superuser; the store''s roles must not be', r;
        END IF;
        EXECUTE format('ALTER ROLE %I LOGIN NOCREATEROLE NOCREATEDB', r);
    END LOOP;
END;
$$;
ALTER ROLE boopd_scan PASSWORD :'scan_password';
ALTER ROLE boopd_import PASSWORD :'import_password';
\endif

-- Role settings. Migration 0003 tries the first two as boopd_owner and
-- only warns without CREATEROLE; set here they hold whatever the client
-- sends. A statement_timeout on the worker and ingest is for roles
-- behind RDS Proxy, which cannot cancel a query; empty resets it.
ALTER ROLE boopd_ro SET default_transaction_read_only = on;

SELECT :'ro_timeout' <> '' AS has_ro_timeout,
       :'worker_timeout' <> '' AS has_worker_timeout,
       :'ingest_timeout' <> '' AS has_ingest_timeout
\gset

\if :has_ro_timeout
    ALTER ROLE boopd_ro SET statement_timeout = :'ro_timeout';
\else
    ALTER ROLE boopd_ro RESET statement_timeout;
\endif

\if :has_worker_timeout
    ALTER ROLE boopd_worker SET statement_timeout = :'worker_timeout';
\else
    ALTER ROLE boopd_worker RESET statement_timeout;
\endif

\if :has_ingest_timeout
    ALTER ROLE boopd_ingest SET statement_timeout = :'ingest_timeout';
\else
    ALTER ROLE boopd_ingest RESET statement_timeout;
\endif

-- The database. RDS may have created it already (the instance's
-- database_name). CREATE DATABASE cannot run in a DO block or a
-- transaction, hence \gexec.
SELECT format('CREATE DATABASE %I', :'dbname')
WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_database WHERE datname = :'dbname')
\gexec

-- Ownership. Since PostgreSQL 16 a CREATEROLE user holds only ADMIN
-- OPTION on the roles it creates, and giving a database to a role needs
-- SET ROLE to it. Without INHERIT the admin gains none of the owner's
-- privileges passively (IMPL-0008 OQ12).
GRANT boopd_owner TO CURRENT_USER WITH SET TRUE, INHERIT FALSE;

-- After the first run the admin no longer owns the database and could
-- not alter it again, so this runs only when the owner differs.
SELECT format('ALTER DATABASE %I OWNER TO boopd_owner', :'dbname')
FROM pg_catalog.pg_database
WHERE datname = :'dbname'
  AND datdba <> 'boopd_owner'::regrole
\gexec

//go:build integration

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package store_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// The chart's store setup (IMPL-0008 Phase 1): charts/boopd/files run
// as an admin shaped like the RDS master user, on the production major.
// Nothing here connects as the container's superuser except to create
// that admin.

const (
	setupAdmin     = "rds_admin"
	setupAdminPass = `adm'in"pa\ss $1 %s;--`
	setupDatabase  = "boopd_store"
)

// Passwords a generator may produce: quotes, a backslash, a dollar, a
// percent, spaces and SQL comment marks.
var setupPasswords = map[string]string{
	storetest.RoleOwner:  `ow'ner"s \pass $$ %d -- x`,
	storetest.RoleWorker: `w0rk'er;DROP ROLE boopd_ro;--`,
	storetest.RoleIngest: ` in gest\\ 'q' "d" `,
	storetest.RoleRO:     `r/o:$(id)` + "`id`" + `{}[]&|<>`,
}

// setupServer starts PostgreSQL 18 with the admin role and nothing else.
func setupServer(t *testing.T) *storetest.Server {
	t.Helper()
	srv := storetest.Start(t, storetest.WithImage(storetest.SetupImage), storetest.WithoutRoles())
	srv.CreateAdmin(t, setupAdmin, setupAdminPass)
	return srv
}

// setupEnv is the setup Job's environment with passwords.
func setupEnv(passwords map[string]string) map[string]string {
	return map[string]string{
		"PGUSER":                     setupAdmin,
		"PGPASSWORD":                 setupAdminPass,
		"PGDATABASE":                 "postgres",
		"PGSSLMODE":                  "disable",
		"SETUP_DATABASE":             setupDatabase,
		"SETUP_WAIT_TIMEOUT_SECONDS": "30",
		"SETUP_OWNER_USERNAME":       storetest.RoleOwner,
		"SETUP_OWNER_PASSWORD":       passwords[storetest.RoleOwner],
		"SETUP_WORKER_USERNAME":      storetest.RoleWorker,
		"SETUP_WORKER_PASSWORD":      passwords[storetest.RoleWorker],
		"SETUP_INGEST_USERNAME":      storetest.RoleIngest,
		"SETUP_INGEST_PASSWORD":      passwords[storetest.RoleIngest],
		"SETUP_RO_USERNAME":          storetest.RoleRO,
		"SETUP_RO_PASSWORD":          passwords[storetest.RoleRO],
		"SETUP_RO_STATEMENT_TIMEOUT": "5s",
	}
}

// runSetup runs the script and fails the test on an error or when the
// output carries one of the passwords.
func runSetup(t *testing.T, srv *storetest.Server, env map[string]string) string {
	t.Helper()
	out, err := srv.RunSetup(t, env)
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	assertNoSecrets(t, out, env)
	return out
}

func assertNoSecrets(t *testing.T, out string, env map[string]string) {
	t.Helper()
	for k, v := range env {
		if strings.HasSuffix(k, "PASSWORD") && v != "" && strings.Contains(out, v) {
			t.Errorf("the output contains %s", k)
		}
	}
}

// setupState is everything the setup manages, as the admin sees it.
// Two runs must leave it identical.
func setupState(t *testing.T, srv *storetest.Server) string {
	t.Helper()
	conn := connect(t, srv.UserDSN(setupAdmin, setupAdminPass, "postgres"))

	var b strings.Builder
	for _, q := range []string{
		`SELECT format('%s super=%s createrole=%s createdb=%s login=%s config=%s',
		        rolname, rolsuper, rolcreaterole, rolcreatedb, rolcanlogin, rolconfig)
		 FROM pg_roles WHERE rolname LIKE 'boopd\_%' ORDER BY rolname`,
		`SELECT format('%s owner=%s', datname, datdba::regrole)
		 FROM pg_database WHERE datname = '` + setupDatabase + `'`,
		`SELECT format('%s member=%s grantor=%s admin=%s inherit=%s set=%s',
		        roleid::regrole, member::regrole, grantor::regrole, admin_option, inherit_option, set_option)
		 FROM pg_auth_members WHERE roleid::regrole::text LIKE 'boopd\_%' ORDER BY 1`,
		`SELECT format('setting db=%s role=%s %s', setdatabase, setrole::regrole, setconfig)
		 FROM pg_db_role_setting WHERE setrole::regrole::text LIKE 'boopd\_%' ORDER BY 1`,
	} {
		rows, err := conn.Query(t.Context(), q)
		if err != nil {
			t.Fatalf("state: %v", err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("state: %v", err)
		}
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

func show(t *testing.T, conn *pgx.Conn, param string) string {
	t.Helper()
	var v string
	if err := conn.QueryRow(t.Context(), "SHOW "+param).Scan(&v); err != nil {
		t.Fatalf("SHOW %s: %v", param, err)
	}
	return v
}

func TestStoreSetup(t *testing.T) {
	srv := setupServer(t)
	env := setupEnv(setupPasswords)
	dsn := func(role string, passwords map[string]string) string {
		return srv.UserDSN(role, passwords[role], setupDatabase)
	}

	// The database does not exist: the first run creates it.
	first := runSetup(t, srv, env)
	t.Logf("first run:\n%s", first)

	state := setupState(t, srv)
	t.Logf("state:\n%s", state)
	if want := setupDatabase + " owner=" + storetest.RoleOwner; !strings.Contains(state, want) {
		t.Errorf("state lacks %q", want)
	}
	for _, role := range []string{storetest.RoleOwner, storetest.RoleWorker, storetest.RoleIngest, storetest.RoleRO} {
		if want := role + " super=f createrole=f createdb=f login=t"; !strings.Contains(state, want) {
			t.Errorf("state lacks %q", want)
		}
	}
	if strings.Contains(state, storetest.RoleScan) || strings.Contains(state, storetest.RoleImport) {
		t.Errorf("security is off, but the state has boopd-scan's roles:\n%s", state)
	}

	t.Run("a second run changes nothing", func(t *testing.T) {
		runSetup(t, srv, env)
		if again := setupState(t, srv); again != state {
			t.Errorf("state changed:\n%s\nwas:\n%s", again, state)
		}
	})

	t.Run("the migrations run as the owner", func(t *testing.T) {
		res, err := store.Migrate(t.Context(), dsn(storetest.RoleOwner, setupPasswords), quiet)
		if err != nil {
			t.Fatalf("Migrate: %v", err)
		}
		if res.Version != store.SchemaVersion {
			t.Errorf("version = %d, want %d", res.Version, store.SchemaVersion)
		}
	})

	t.Run("each role logs in", func(t *testing.T) {
		for role := range setupPasswords {
			conn := connect(t, dsn(role, setupPasswords))
			var current string
			if err := conn.QueryRow(t.Context(), "SELECT current_user").Scan(&current); err != nil {
				t.Fatalf("%s: %v", role, err)
			}
			if current != role {
				t.Errorf("current_user = %s, want %s", current, role)
			}
		}
	})

	t.Run("the read-only role's settings hold without client parameters", func(t *testing.T) {
		conn := connect(t, dsn(storetest.RoleRO, setupPasswords))
		if got := show(t, conn, "default_transaction_read_only"); got != "on" {
			t.Errorf("default_transaction_read_only = %s, want on", got)
		}
		if got := show(t, conn, "statement_timeout"); got != "5s" {
			t.Errorf("statement_timeout = %s, want 5s", got)
		}
		if _, err := conn.Exec(t.Context(), "CREATE TABLE ro_must_not (id int)"); err == nil {
			t.Error("boopd_ro created a table")
		}
	})

	t.Run("a rotated password replaces the old one", func(t *testing.T) {
		rotated := maps.Clone(setupPasswords)
		rotated[storetest.RoleWorker] = `n3w'w0rker"pass\`
		runSetup(t, srv, setupEnv(rotated))

		_, err := pgx.Connect(t.Context(), dsn(storetest.RoleWorker, setupPasswords))
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "28P01" {
			t.Errorf("old password: err = %v, want 28P01", err)
		}
		connect(t, dsn(storetest.RoleWorker, rotated))
		// The others keep theirs.
		connect(t, dsn(storetest.RoleIngest, setupPasswords))
	})

	t.Run("a worker statement timeout is set, then reset", func(t *testing.T) {
		with := setupEnv(setupPasswords)
		with["SETUP_WORKER_STATEMENT_TIMEOUT"] = "30s"
		runSetup(t, srv, with)
		if got := show(t, connect(t, dsn(storetest.RoleWorker, setupPasswords)), "statement_timeout"); got != "30s" {
			t.Errorf("statement_timeout = %s, want 30s", got)
		}
		if got := show(t, connect(t, dsn(storetest.RoleIngest, setupPasswords)), "statement_timeout"); got != "0" {
			t.Errorf("ingest statement_timeout = %s, want 0", got)
		}

		runSetup(t, srv, env)
		if got := show(t, connect(t, dsn(storetest.RoleWorker, setupPasswords)), "statement_timeout"); got != "0" {
			t.Errorf("statement_timeout = %s after reset, want 0", got)
		}
		if again := setupState(t, srv); again != state {
			t.Errorf("state did not return:\n%s\nwas:\n%s", again, state)
		}
	})
}

// RDS creates the instance's database_name itself, owned by the master
// user: the run gives it to boopd_owner.
func TestStoreSetup_ExistingDatabase(t *testing.T) {
	srv := setupServer(t)
	admin := connect(t, srv.UserDSN(setupAdmin, setupAdminPass, "postgres"))
	if _, err := admin.Exec(t.Context(), "CREATE DATABASE "+setupDatabase); err != nil {
		t.Fatalf("create database: %v", err)
	}

	env := setupEnv(setupPasswords)
	runSetup(t, srv, env)
	runSetup(t, srv, env)

	if state, want := setupState(t, srv), setupDatabase+" owner="+storetest.RoleOwner; !strings.Contains(state, want) {
		t.Errorf("state lacks %q:\n%s", want, state)
	}
	if _, err := store.Migrate(t.Context(), srv.UserDSN(storetest.RoleOwner, setupPasswords[storetest.RoleOwner], setupDatabase), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
}

// A role Secret wired to another role stops the run before any SQL.
func TestStoreSetup_WrongUsername(t *testing.T) {
	srv := setupServer(t)
	env := setupEnv(setupPasswords)
	env["SETUP_WORKER_USERNAME"] = storetest.RoleIngest

	out, err := srv.RunSetup(t, env)
	if err == nil {
		t.Fatalf("setup succeeded:\n%s", out)
	}
	if want := "expected " + storetest.RoleWorker; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	assertNoSecrets(t, out, env)

	if state := setupState(t, srv); state != "" {
		t.Errorf("the run changed the server:\n%s", state)
	}
}

// A missing input is named, not printed, and nothing runs.
func TestStoreSetup_MissingPassword(t *testing.T) {
	srv := setupServer(t)
	env := setupEnv(setupPasswords)
	delete(env, "SETUP_RO_PASSWORD")

	out, err := srv.RunSetup(t, env)
	if err == nil {
		t.Fatalf("setup succeeded:\n%s", out)
	}
	if !strings.Contains(out, "SETUP_RO_PASSWORD") {
		t.Errorf("output does not name the variable:\n%s", out)
	}
	assertNoSecrets(t, out, env)

	if state := setupState(t, srv); state != "" {
		t.Errorf("the run changed the server:\n%s", state)
	}
}

// With security on the setup also makes boopd-scan's roles, which log
// in, and the migrations grant them their tables (IMPL-0007 9.10).
func TestStoreSetup_Security(t *testing.T) {
	srv := setupServer(t)
	passwords := maps.Clone(setupPasswords)
	passwords[storetest.RoleScan] = `sc'an "$x" \ --`
	passwords[storetest.RoleImport] = `im;port %s $$`
	env := setupEnv(passwords)
	env["SETUP_SECURITY"] = "true"
	env["SETUP_SCAN_USERNAME"], env["SETUP_SCAN_PASSWORD"] = storetest.RoleScan, passwords[storetest.RoleScan]
	env["SETUP_IMPORT_USERNAME"], env["SETUP_IMPORT_PASSWORD"] = storetest.RoleImport, passwords[storetest.RoleImport]

	runSetup(t, srv, env)
	state := setupState(t, srv)
	for _, role := range []string{storetest.RoleScan, storetest.RoleImport} {
		if want := role + " super=f createrole=f createdb=f login=t"; !strings.Contains(state, want) {
			t.Errorf("state lacks %q:\n%s", want, state)
		}
	}
	runSetup(t, srv, env)
	if again := setupState(t, srv); again != state {
		t.Errorf("a second run changed the state:\n%s\nwas:\n%s", again, state)
	}
	if _, err := store.Migrate(t.Context(), srv.UserDSN(storetest.RoleOwner, passwords[storetest.RoleOwner], setupDatabase), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	conn := connect(t, srv.UserDSN(storetest.RoleScan, passwords[storetest.RoleScan], setupDatabase))
	var insert bool
	if err := conn.QueryRow(t.Context(), "SELECT has_table_privilege('scans', 'INSERT')").Scan(&insert); err != nil || !insert {
		t.Errorf("boopd_scan INSERT on scans = %v, %v; want granted", insert, err)
	}
	connect(t, srv.UserDSN(storetest.RoleImport, passwords[storetest.RoleImport], setupDatabase))

	t.Run("a Secret for another role is refused", func(t *testing.T) {
		bad := maps.Clone(env)
		bad["SETUP_SCAN_USERNAME"] = storetest.RoleImport
		out, err := srv.RunSetup(t, bad)
		if err == nil || !strings.Contains(out, "the scan role's Secret is for another username") {
			t.Errorf("setup = %v\n%s; want the username refused", err, out)
		}
	})
}

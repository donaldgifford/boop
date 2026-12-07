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

// Package storetest starts a Postgres container for tests. It is
// imported only from tests under the integration build tag.
//
// The container runs a pinned image through the docker CLI, so a test
// run never silently moves to a new server, and it is removed when the
// test finishes.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Image is the pinned Postgres image (IMPL-0005 OQ2).
const Image = "postgres:17.12-alpine"

// SetupImage is the image the chart's store setup Job runs
// (store.setup.image), and the server its tests run against: the
// production major, with the psql that ships (IMPL-0008 OQ9, OQ14).
const SetupImage = "postgres:18.4"

const (
	user     = "boopd"
	password = "boopd"
	database = "boopd"

	// readyTimeout bounds the wait for the server to accept connections.
	readyTimeout = 60 * time.Second
)

// The roles the operator creates (DESIGN-0004 § Database roles, OQ8;
// DESIGN-0006 adds the two boopd-scan roles).
const (
	RoleOwner  = "boopd_owner"
	RoleWorker = "boopd_worker"
	RoleIngest = "boopd_ingest"
	RoleRO     = "boopd_ro"

	// RoleScan and RoleImport are boopd-scan's roles: the scan worker's
	// and the importer's (DESIGN-0006 § Database roles).
	RoleScan   = "boopd_scan"
	RoleImport = "boopd_import"
)

// Server is a running Postgres container.
type Server struct {
	// DSN connects as the superuser.
	DSN string
	// Container is the docker container ID.
	Container string

	hostPort string
}

// RoleDSN connects as one of the roles; the password is the role name.
func (s *Server) RoleDSN(role string) string {
	return fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable", role, role, s.hostPort, database)
}

// OwnerDSN connects as boopd_owner, which owns the database and so the
// public schema, the way migrate runs in a cluster.
func (s *Server) OwnerDSN() string { return s.RoleDSN(RoleOwner) }

// Option changes how Start runs the server.
type Option func(*options)

type options struct {
	image string
	roles bool
}

// WithImage runs image instead of Image.
func WithImage(image string) Option {
	return func(o *options) { o.image = image }
}

// WithoutRoles leaves the six roles uncreated and the database with
// the superuser, for tests of the setup that creates them.
func WithoutRoles() Option {
	return func(o *options) { o.roles = false }
}

// Start runs Postgres in a container on a free host port, waits until it
// accepts connections, and removes the container when tb finishes.
func Start(tb testing.TB, opts ...Option) *Server {
	tb.Helper()

	ctx := tb.Context()

	o := options{image: Image, roles: true}
	for _, opt := range opts {
		opt(&o)
	}

	//nolint:gosec // G204: the image is a test's own pin.
	out, err := exec.CommandContext(ctx, "docker", "run", "--detach", "--rm",
		"--env", "POSTGRES_USER="+user,
		"--env", "POSTGRES_PASSWORD="+password,
		"--env", "POSTGRES_DB="+database,
		"--publish", "127.0.0.1::5432",
		o.image,
	).Output()
	if err != nil {
		tb.Fatalf("storetest: start %s: %v", o.image, stderr(err))
	}

	id := strings.TrimSpace(string(out))
	tb.Cleanup(func() {
		// tb's context is done by now, so the removal gets its own.
		//nolint:gosec // G204: id is the container docker returned.
		if err := exec.CommandContext(context.Background(), "docker", "rm", "--force", id).Run(); err != nil {
			tb.Logf("storetest: remove container %s: %v", id, err)
		}
	})

	port, err := hostPort(ctx, id)
	if err != nil {
		tb.Fatalf("storetest: %v", err)
	}

	addr := net.JoinHostPort("127.0.0.1", port)
	srv := &Server{
		DSN:       fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable", user, password, addr, database),
		Container: id,
		hostPort:  addr,
	}
	if err := waitReady(ctx, srv.DSN); err != nil {
		tb.Fatalf("storetest: %s did not become ready: %v", o.image, err)
	}
	if o.roles {
		if err := createRoles(ctx, srv.DSN); err != nil {
			tb.Fatalf("storetest: %v", err)
		}
	}

	return srv
}

// UserDSN connects as user to database through the host port, where the
// server asks for the password (in the container, loopback is trusted).
func (s *Server) UserDSN(user, pass, db string) string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     s.hostPort,
		Path:     "/" + db,
		RawQuery: "sslmode=disable",
	}

	return u.String()
}

// CreateAdmin creates a login role shaped like the RDS master user: not
// a superuser, with CREATEROLE and CREATEDB. The setup tests connect as
// it and never as the container's superuser.
func (s *Server) CreateAdmin(tb testing.TB, name, pass string) {
	tb.Helper()

	ctx := tb.Context()

	conn, err := pgx.Connect(ctx, s.DSN)
	if err != nil {
		tb.Fatalf("storetest: connect to create %s: %v", name, err)
	}
	defer func() {
		if cerr := conn.Close(context.WithoutCancel(ctx)); cerr != nil {
			tb.Logf("storetest: close: %v", cerr)
		}
	}()

	// CREATE ROLE takes no parameters; format() quotes both.
	var stmt string
	if err := conn.QueryRow(ctx,
		"SELECT format('CREATE ROLE %I LOGIN NOSUPERUSER CREATEROLE CREATEDB PASSWORD %L', $1::text, $2::text)",
		name, pass,
	).Scan(&stmt); err != nil {
		tb.Fatalf("storetest: build CREATE ROLE %s: %v", name, err)
	}
	if _, err := conn.Exec(ctx, stmt); err != nil {
		tb.Fatalf("storetest: create role %s: %v", name, err)
	}
}

// RunSetup runs the chart's store-setup.sh, and through it
// store-setup.sql, in a SetupImage container the way the setup Job's
// pod does: not root, a read-only root filesystem, and the files
// mounted read-only. env is the Job's environment; PGHOST and PGPORT
// are set to the server's address on the container network, where it
// checks passwords. It returns the combined output.
func (s *Server) RunSetup(tb testing.TB, env map[string]string) (string, error) {
	tb.Helper()

	ctx := tb.Context()

	ip, err := containerIP(ctx, s.Container)
	if err != nil {
		tb.Fatalf("storetest: %v", err)
	}

	all := map[string]string{"HOME": "/tmp", "PGHOST": ip, "PGPORT": "5432"}
	maps.Copy(all, env)

	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	args := make([]string, 0, 16+2*len(keys))
	args = append(args,
		"run", "--rm",
		"--user", "65532:65532",
		"--read-only",
		"--tmpfs", "/tmp",
		"--cap-drop", "ALL",
		"--volume", chartFiles(tb)+":/setup:ro",
	)
	for _, k := range keys {
		args = append(args, "-e", k+"="+all[k])
	}
	args = append(args, SetupImage, "sh", "/setup/store-setup.sh")

	//nolint:gosec // G204: a test's own arguments to the docker CLI.
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("run store-setup.sh: %w", err)
	}

	return string(out), nil
}

// chartFiles is charts/boopd/files in this source tree.
func chartFiles(tb testing.TB) string {
	tb.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		tb.Fatal("storetest: cannot locate the source tree")
	}

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "charts", "boopd", "files")
}

// containerIP reads the container's address on docker's network.
func containerIP(ctx context.Context, id string) (string, error) {
	//nolint:gosec // G204: id is the container docker returned.
	out, err := exec.CommandContext(ctx, "docker", "inspect", "--format",
		"{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", id).Output()
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", id, stderr(err))
	}

	ip := strings.TrimSpace(string(out))
	if ip == "" {
		return "", fmt.Errorf("container %s has no address", id)
	}

	return ip, nil
}

// createRoles creates the six roles with LOGIN and makes boopd_owner
// the database's owner. None is a superuser or has CREATEROLE.
func createRoles(ctx context.Context, dsn string) (err error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect to create roles: %w", err)
	}
	defer func() {
		if cerr := conn.Close(context.WithoutCancel(ctx)); cerr != nil && err == nil {
			err = fmt.Errorf("close: %w", cerr)
		}
	}()

	for _, role := range []string{RoleOwner, RoleWorker, RoleIngest, RoleRO, RoleScan, RoleImport} {
		ident := pgx.Identifier{role}.Sanitize()
		if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", ident, role)); err != nil {
			return fmt.Errorf("create role %s: %w", role, err)
		}
	}
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+database+" OWNER TO "+RoleOwner); err != nil {
		return fmt.Errorf("give the database to %s: %w", RoleOwner, err)
	}

	return nil
}

// hostPort reads the host port docker bound to the container's 5432.
func hostPort(ctx context.Context, id string) (string, error) {
	//nolint:gosec // G204: id is the container docker returned.
	out, err := exec.CommandContext(ctx, "docker", "port", id, "5432/tcp").Output()
	if err != nil {
		return "", fmt.Errorf("read port of %s: %w", id, stderr(err))
	}

	// One line per bound address, such as "127.0.0.1:55012".
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")

	_, port, err := net.SplitHostPort(line)
	if err != nil {
		return "", fmt.Errorf("parse port %q: %w", line, err)
	}

	return port, nil
}

// waitReady polls until a connection succeeds. The image's entrypoint
// restarts the server once after initdb, so one success is not enough
// on its own; a query proves the final server is up.
func waitReady(ctx context.Context, dsn string) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()

	var last error
	for {
		if last = ping(ctx, dsn); last == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last error: %w)", ctx.Err(), last)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func ping(ctx context.Context, dsn string) (err error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() {
		if cerr := conn.Close(context.WithoutCancel(ctx)); cerr != nil && err == nil {
			err = fmt.Errorf("close: %w", cerr)
		}
	}()

	var one int
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("query: %w", err)
	}

	return nil
}

// stderr adds the command's stderr to an exec error.
func stderr(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}

	return err
}

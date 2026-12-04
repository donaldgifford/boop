//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The store setup e2e (IMPL-0008 Phase 4): PostgreSQL 18 with an admin
// shaped like the RDS master user and nothing else, and the chart with
// the store and its setup Job on.
const (
	setupPostgresImage = "postgres:18.4" // the chart's store.setup.image; storetest.SetupImage
	setupAdmin         = "rds_admin"
	setupAdminPass     = `adm'in pa\ss $1 %s;--`
	setupDatabase      = "boopd"
	setupComponent     = "app.kubernetes.io/component=store-setup"
	migrateComponent   = "app.kubernetes.io/component=migrate"
)

// The four roles by DSN key, with passwords a generator may produce.
var setupRoles = map[string]struct{ short, role, pass string }{
	"owner-dsn":  {"owner", "boopd_owner", `ow'ner"s \pass $$ %d -- x`},
	"worker-dsn": {"worker", "boopd_worker", `w0rk'er;DROP ROLE boopd_ro;--`},
	"ingest-dsn": {"ingest", "boopd_ingest", ` in gest\\ 'q' "d" `},
	"ro-dsn":     {"ro", "boopd_ro", `r/o:$(id){}[]&|<>@#?`},
}

// TestChart_StoreSetup helm-installs the chart with store.setup.enabled
// against a Postgres that has only the admin: the setup hook creates the
// database and the roles, migrate then runs as boopd_owner, and the
// worker comes up on its own DSN. A rotation through `helm upgrade`
// replaces a role's password.
//
//nolint:tparallel // ordered subtests: the rotation runs last
func TestChart_StoreSetup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	h := installChart(ctx, t, func(ctx context.Context, t *testing.T, h *chartHarness, values map[string]any) {
		t.Helper()
		deploySetupPostgres(ctx, t, h)

		roles := map[string]any{}
		for _, r := range setupRoles {
			roles[r.short] = map[string]any{"existingSecret": "boopd-db-" + r.short}
		}
		values["networkPolicies"] = map[string]any{"enabled": true}
		values["store"] = map[string]any{
			"enabled":        true,
			"existingSecret": "boopd-store",
			"setup": map[string]any{
				"enabled":  true,
				"host":     "postgres." + h.env.Namespace + ".svc",
				"sslmode":  "disable", // the test server has no certificate
				"database": setupDatabase,
				"admin":    map[string]any{"existingSecret": "boopd-db-admin"},
				"roles":    roles,
			},
		}
	})
	cs, ns := h.env.Clientset, h.env.Namespace

	setup := onlyJob(ctx, t, h, setupComponent)
	migrate := onlyJob(ctx, t, h, migrateComponent)
	if setup.Status.Succeeded != 1 || migrate.Status.Succeeded != 1 {
		t.Fatalf("setup succeeded=%d migrate succeeded=%d, want 1 and 1", setup.Status.Succeeded, migrate.Status.Succeeded)
	}
	if setup.Status.CompletionTime == nil || migrate.Status.StartTime == nil ||
		migrate.Status.StartTime.Before(setup.Status.CompletionTime) {
		t.Errorf("migrate started %v, before the setup Job completed %v", migrate.Status.StartTime, setup.Status.CompletionTime)
	}
	if setup.Spec.TTLSecondsAfterFinished != nil {
		t.Errorf("the setup Job has a TTL: %d", *setup.Spec.TTLSecondsAfterFinished)
	}

	t.Run("the setup pod is hardened and prints no password", func(t *testing.T) {
		pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: setupComponent})
		if err != nil || len(pods.Items) == 0 {
			t.Fatalf("no setup pod: %v", err)
		}
		pod := pods.Items[len(pods.Items)-1]
		c := pod.Spec.Containers[0]
		if sc := c.SecurityContext; sc == nil || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
			sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
			t.Errorf("container security context = %+v, want non-root on a read-only root filesystem", sc)
		}
		if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
			t.Error("the setup pod mounts a ServiceAccount token")
		}
		if c.Image != setupPostgresImage {
			t.Errorf("image = %s, want %s", c.Image, setupPostgresImage)
		}

		log := setupPodLog(ctx, t, h, pod.Name)
		t.Logf("setup log:\n%s", log)
		if strings.Contains(log, setupAdminPass) {
			t.Error("the setup log contains the admin's password")
		}
		for _, r := range setupRoles {
			if strings.Contains(log, r.pass) {
				t.Errorf("the setup log contains %s's password", r.role)
			}
		}
	})

	port := forward(ctx, t, h.env, "app=postgres", 5432)
	dsn := func(user, pass string) string {
		u := url.URL{
			Scheme: "postgres", User: url.UserPassword(user, pass),
			Host: fmt.Sprintf("127.0.0.1:%d", port), Path: "/" + setupDatabase, RawQuery: "sslmode=disable",
		}
		return u.String()
	}

	t.Run("each role logs in and the owner owns the database", func(t *testing.T) {
		for _, r := range setupRoles {
			conn, err := pgx.Connect(ctx, dsn(r.role, r.pass))
			if err != nil {
				t.Fatalf("connect as %s: %v", r.role, err)
			}
			var owner string
			err = conn.QueryRow(ctx, "SELECT datdba::regrole::text FROM pg_database WHERE datname = current_database()").Scan(&owner)
			_ = conn.Close(ctx)
			if err != nil || owner != "boopd_owner" {
				t.Errorf("as %s: database owner = %q, %v; want boopd_owner", r.role, owner, err)
			}
		}
	})

	t.Run("the read-only role's settings hold", func(t *testing.T) {
		ro := setupRoles["ro-dsn"]
		conn, err := pgx.Connect(ctx, dsn(ro.role, ro.pass))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		var readOnly, timeout string
		if err := conn.QueryRow(ctx, "SELECT current_setting('default_transaction_read_only'), current_setting('statement_timeout')").
			Scan(&readOnly, &timeout); err != nil {
			t.Fatal(err)
		}
		if readOnly != "on" || timeout != "5s" {
			t.Errorf("default_transaction_read_only = %s, statement_timeout = %s; want on, 5s", readOnly, timeout)
		}
	})

	t.Run("a rotated password takes effect on upgrade", func(t *testing.T) {
		worker := setupRoles["worker-dsn"]
		const rotated = `n3w'w0rker"pass\`

		patchSecret(ctx, t, h, "boopd-db-worker", "password", []byte(rotated))
		patchSecret(ctx, t, h, "boopd-store", "worker-dsn", []byte(clusterDSN(ns, worker.role, rotated)))

		// With the policies in place from the install, this run's pod
		// reaches Postgres under its own NetworkPolicy.
		helm(ctx, t, "upgrade", "boopd", "../../charts/boopd", "--namespace", ns,
			"--reuse-values", "--set", "store.setup.rotation=rotated-1", "--wait", "--timeout", "4m")

		_, err := pgx.Connect(ctx, dsn(worker.role, worker.pass))
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "28P01" {
			t.Errorf("old password: err = %v, want 28P01", err)
		}
		conn, err := pgx.Connect(ctx, dsn(worker.role, rotated))
		if err != nil {
			t.Fatalf("new password: %v", err)
		}
		_ = conn.Close(ctx)

		again := onlyJob(ctx, t, h, setupComponent)
		if again.Status.Succeeded != 1 || again.UID == setup.UID {
			t.Errorf("the setup Job did not run again on upgrade: succeeded=%d", again.Status.Succeeded)
		}
	})
}

// clusterDSN is a role's DSN as the pods use it.
func clusterDSN(ns, role, pass string) string {
	u := url.URL{
		Scheme: "postgres", User: url.UserPassword(role, pass),
		Host: "postgres." + ns + ".svc:5432", Path: "/" + setupDatabase, RawQuery: "sslmode=disable",
	}
	return u.String()
}

// deploySetupPostgres runs PostgreSQL 18 with only the admin role, a
// login with CREATEROLE and CREATEDB that is not a superuser, and no
// database for the store. It writes the admin's Secret, one Secret per
// role with its username and password (the shape External Secrets makes)
// and the boopd-store DSN Secret from the same passwords.
func deploySetupPostgres(ctx context.Context, t *testing.T, h *chartHarness) {
	t.Helper()
	cs, ns := h.env.Clientset, h.env.Namespace

	init := fmt.Sprintf("CREATE ROLE %s LOGIN NOSUPERUSER CREATEROLE CREATEDB PASSWORD '%s';\n",
		setupAdmin, strings.ReplaceAll(setupAdminPass, "'", "''"))
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "postgres-init"}, Data: map[string]string{"admin.sql": init}}
	if _, err := cs.CoreV1().ConfigMaps(ns).Create(ctx, cm, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create postgres-init: %v", err)
	}

	h.secret(ctx, t, "boopd-db-admin", map[string][]byte{"username": []byte(setupAdmin), "password": []byte(setupAdminPass)})
	dsns := make(map[string][]byte, len(setupRoles))
	for key, r := range setupRoles {
		h.secret(ctx, t, "boopd-db-"+r.short, map[string][]byte{"username": []byte(r.role), "password": []byte(r.pass)})
		dsns[key] = []byte(clusterDSN(ns, r.role, r.pass))
	}
	h.secret(ctx, t, "boopd-store", dsns)

	labels := map[string]string{"app": "postgres"}
	emptyDir := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "postgres"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					// The Debian image's postgres user.
					SecurityContext: restrictedPod(999),
					Containers: []corev1.Container{{
						Name: "postgres", Image: setupPostgresImage, ImagePullPolicy: corev1.PullIfNotPresent,
						Env: []corev1.EnvVar{
							{Name: "POSTGRES_PASSWORD", Value: pgSuperuser},
							{Name: "PGDATA", Value: "/var/lib/postgresql/data/pgdata"},
							// The image trusts loopback by default; a
							// port-forward arrives there, and the test
							// must be asked for the passwords.
							{Name: "POSTGRES_INITDB_ARGS", Value: "--auth-host=scram-sha-256"},
						},
						Ports: []corev1.ContainerPort{{Name: "postgres", ContainerPort: 5432}},
						ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{
							Command: []string{"pg_isready", "-h", "127.0.0.1"},
						}}, PeriodSeconds: 2},
						SecurityContext: restrictedContainer(false),
						VolumeMounts: []corev1.VolumeMount{
							{Name: "data", MountPath: "/var/lib/postgresql/data"},
							{Name: "run", MountPath: "/var/run/postgresql"},
							{Name: "init", MountPath: "/docker-entrypoint-initdb.d", ReadOnly: true},
						},
					}},
					Volumes: []corev1.Volume{
						{Name: "data", VolumeSource: emptyDir},
						{Name: "run", VolumeSource: emptyDir},
						{Name: "init", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: "postgres-init"},
						}}},
					},
				},
			},
		},
	}
	createAndWait(ctx, t, h, dep, 5432)
}

// onlyJob returns the one Job with the component label.
func onlyJob(ctx context.Context, t *testing.T, h *chartHarness, selector string) batchv1.Job {
	t.Helper()
	jobs, err := h.env.Clientset.BatchV1().Jobs(h.env.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil || len(jobs.Items) != 1 {
		t.Fatalf("jobs for %s: %d, %v; want 1", selector, len(jobs.Items), err)
	}
	return jobs.Items[0]
}

func setupPodLog(ctx context.Context, t *testing.T, h *chartHarness, pod string) string {
	t.Helper()
	rc, err := h.env.Clientset.CoreV1().Pods(h.env.Namespace).GetLogs(pod, &corev1.PodLogOptions{}).Stream(ctx)
	if err != nil {
		t.Fatalf("logs of %s: %v", pod, err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read logs of %s: %v", pod, err)
	}
	return string(b)
}

// patchSecret replaces one key of a Secret.
func patchSecret(ctx context.Context, t *testing.T, h *chartHarness, name, key string, value []byte) {
	t.Helper()
	secrets := h.env.Clientset.CoreV1().Secrets(h.env.Namespace)
	s, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret %s: %v", name, err)
	}
	s.Data[key] = value
	if _, err := secrets.Update(ctx, s, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update secret %s: %v", name, err)
	}
}

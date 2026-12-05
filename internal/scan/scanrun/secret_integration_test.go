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

package scanrun_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/scan/scanrun"
	_ "github.com/donaldgifford/boop/internal/scan/trivy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
	"github.com/donaldgifford/boop/internal/workflows"
)

// bucket is an object store the upload step writes and RecordScan
// reads.
type bucket struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (b *bucket) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.m[key] = bytes.Clone(data)
	return artifacts.Object{Key: key, Size: int64(len(data))}, nil
}

func (b *bucket) Get(_ context.Context, key, _ string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[key], nil
}

// TestSecret_NowhereStored runs a trivy output that holds a planted
// secret in clear (a scanner that did not redact) through the upload
// step, RecordScan and the store, then searches every object, event and
// table row for any text of it: there is none, and the finding is there
// (IMPL-0007 8.6, Phase 8 criterion 2).
func TestSecret_NowhereStored(t *testing.T) {
	planted := "ghp_" + "boopFakeToken0123456789abcdefghijklm"
	raw, err := os.ReadFile("../testdata/trivy/secret.json")
	if err != nil {
		t.Fatal(err)
	}
	unredacted := strings.ReplaceAll(string(raw), "****************************************", planted)
	if !strings.Contains(unredacted, planted) {
		t.Fatal("the planted secret is not in the scanner output")
	}

	// The scan Job's upload step.
	dir := t.TempDir()
	if err := os.WriteFile(scan.OutputFile(dir, "trivy"), []byte(unredacted), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scan.ExitFile(dir, "trivy"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &bucket{m: map[string][]byte{}}
	rep, err := scan.Upload(t.Context(), b, &scan.UploadOptions{Dir: dir, RepoID: 7, SHA: "abc", Runners: []string{"trivy"}})
	if err != nil || len(rep.Objects) != 1 {
		t.Fatalf("Upload = %+v, %v", rep, err)
	}

	// RecordScan into Postgres, as boopd-scan's role.
	srv := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), srv.OwnerDSN(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(t.Context(), srv.RoleDSN(storetest.RoleScan))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a := scanrun.New(&scanrun.Deps{Config: &config.Config{}, Store: store.New(pool, storetest.RoleScan, nil), Objects: b})
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	o := rep.Objects[0]
	got, err := a.RecordScan(t.Context(), &workflows.RecordScanInput{InstallationID: 20, RepoID: 7, Result: workflows.ScanRunResult{
		ScanID: "s1", CommitSHA: "abc", Outcome: workflows.ScanSucceeded, StartedAt: now, FinishedAt: now.Add(time.Minute),
		Runners: []string{"trivy"}, Exits: map[string]int{"trivy": 0},
		Objects: []workflows.ScanObject{{Runner: o.Runner, Key: o.Key, SHA256: o.SHA256, Size: o.Size}},
	}})
	if err != nil || got.Findings != 1 {
		t.Fatalf("RecordScan = %+v, %v; want the one secret", got, err)
	}

	// Any text of the match: the token, its body, the redacted line.
	needles := []string{planted, "boopFakeToken", "GITHUB_TOKEN", "****"}
	for key, data := range b.m {
		for _, n := range needles {
			if bytes.Contains(data, []byte(n)) {
				t.Errorf("object %s holds %q", key, n)
			}
		}
	}
	owner, err := store.Open(t.Context(), srv.OwnerDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	rows, err := owner.Query(t.Context(),
		`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(tables) == 0 {
		t.Fatalf("tables = %v, %v", tables, err)
	}
	for _, table := range tables {
		for _, n := range needles {
			var hits int
			q := fmt.Sprintf(`SELECT count(*) FROM %s AS t WHERE strpos(t::text, $1) > 0`, pgx.Identifier{table}.Sanitize())
			if err := owner.QueryRow(t.Context(), q, n).Scan(&hits); err != nil {
				t.Fatalf("%s: %v", table, err)
			}
			if hits != 0 {
				t.Errorf("table %s: %d rows hold %q", table, hits, n)
			}
		}
	}
	var secrets int
	if err := owner.QueryRow(t.Context(),
		`SELECT count(*) FROM findings WHERE kind = 'secret' AND rule_id = 'github-pat'`).Scan(&secrets); err != nil || secrets != 1 {
		t.Errorf("secret findings = %d, %v; want 1", secrets, err)
	}
}

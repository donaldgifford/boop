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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/artifacts/artifactstest"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// objectsFixture is a migrated store, an object store, and a Store as
// boopd_scan reading it.
type objectsFixture struct {
	owner   *pgxpool.Pool
	scan    *store.Store
	objects *artifacts.Client
	cfg     *artifacts.Config
}

func newObjectsFixture(t *testing.T) *objectsFixture {
	t.Helper()
	srv := migrated(t)
	cfg := artifactstest.Floci(t)
	c, err := artifacts.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &objectsFixture{
		owner:   pool(t, srv.OwnerDSN()),
		scan:    store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil).WithObjects(c),
		objects: c,
		cfg:     cfg,
	}
}

// oversized writes a set of n findings as an object and returns the
// findings.synced event that names it.
func (f *objectsFixture) oversized(t *testing.T, repoID int64, scanID string, n int) store.Event {
	t.Helper()
	set := make([]findings.Finding, n)
	for i := range set {
		set[i] = vuln(fmt.Sprintf("f%05d", i), fmt.Sprintf("CVE-2026-%d", i))
	}
	data, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := f.objects.Put(t.Context(), artifacts.FindingsKey(repoID, scanID, "grype"), data)
	if err != nil {
		t.Fatal(err)
	}
	return ev(store.KindFindingsSynced, store.FindingsSyncedKey(repoID, "grype", scanID), base, repoID,
		&store.FindingsSynced{
			V: 1, ScanID: scanID, Source: "grype", ObservedAt: base, Full: true,
			ObjectKey: obj.Key, SHA256: obj.SHA256, Count: n,
		})
}

func TestFindingsSynced_FromObject(t *testing.T) {
	f := newObjectsFixture(t)
	ctx := t.Context()
	const repo, n = 500, store.MaxInlineFindings + 1

	e := f.oversized(t, repo, "big", n)
	if err := f.scan.Append(ctx, e); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if got := count(t, f.owner, "SELECT count(*) FROM findings WHERE repo_id = $1 AND state = 'open'", repo); got != n {
		t.Errorf("findings = %d, want %d from the object", got, n)
	}
	// The event keeps the key, not the set.
	var data string
	if err := f.owner.QueryRow(ctx, "SELECT data::text FROM events WHERE key = $1", e.Key).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(data, `"findings"`) || !strings.Contains(data, `"object_key"`) {
		t.Errorf("event data = %.200s, want the object key and no set", data)
	}

	t.Run("rebuild reads the object again", func(t *testing.T) {
		before := snapshot(t, f.owner, "findings", fmt.Sprintf("repo_id = %d", repo))
		res, err := store.Rebuild(ctx, f.owner, f.objects, 100, quiet)
		if err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if res.MissingObjects != 0 {
			t.Errorf("Rebuild = %+v, want no missing objects", res)
		}
		if after := snapshot(t, f.owner, "findings", fmt.Sprintf("repo_id = %d", repo)); after != before {
			t.Error("rebuilt findings differ from the applied ones")
		}
	})

	t.Run("without an object store the append fails", func(t *testing.T) {
		bare := store.New(f.owner, storetest.RoleOwner, nil)
		err := bare.Append(ctx, f.oversized(t, repo+1, "big2", 1))
		if !errors.Is(err, store.ErrNoObjects) {
			t.Errorf("Append = %v, want ErrNoObjects", err)
		}
	})

	t.Run("a tampered object fails its checksum", func(t *testing.T) {
		e := f.oversized(t, repo+2, "tampered", 2)
		d := e.Data.(*store.FindingsSynced)
		if _, err := artifactstest.S3(f.cfg).PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(f.cfg.Bucket), Key: aws.String(d.ObjectKey), Body: strings.NewReader("[]"),
			Metadata: map[string]string{"sha256": d.SHA256},
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.scan.Append(ctx, e); !errors.Is(err, artifacts.ErrChecksum) {
			t.Errorf("Append = %v, want ErrChecksum", err)
		}
		if got := count(t, f.owner, "SELECT count(*) FROM findings WHERE repo_id = $1", repo+2); got != 0 {
			t.Errorf("findings = %d after a failed append, want 0", got)
		}
	})

	t.Run("rebuild skips an event whose object is gone", func(t *testing.T) {
		if err := f.objects.Delete(ctx, e.Data.(*store.FindingsSynced).ObjectKey); err != nil {
			t.Fatal(err)
		}
		res, err := store.Rebuild(ctx, f.owner, f.objects, 100, quiet)
		if err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if res.MissingObjects != 1 {
			t.Errorf("Rebuild = %+v, want one missing object", res)
		}
	})
}

// TestRebuild_RestoresSBOMFromObject: once the sbom.stored event has
// aged out, a rebuild restores the current SBOM and its components from
// the SBOM object.
func TestRebuild_RestoresSBOMFromObject(t *testing.T) {
	f := newObjectsFixture(t)
	ctx := t.Context()
	const repo = 510

	data, err := os.ReadFile("../scan/testdata/syft/node.cdx.json")
	if err != nil {
		t.Fatal(err)
	}
	obj, err := f.objects.Put(ctx, artifacts.SBOMKey(repo, "abc", "syft", "cyclonedx"), data)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := findings.ComponentsFromCycloneDX(data)
	if err != nil {
		t.Fatal(err)
	}
	e := ev(store.KindSBOMStored, store.SBOMStoredKey(repo, "syft", obj.SHA256), base, repo, &store.SBOMStored{
		V: 1,
		SBOM: findings.SBOM{
			RepoID: repo, CommitSHA: "abc", Source: "syft", Format: "cyclonedx-json",
			ObjectKey: obj.Key, SHA256: obj.SHA256, GeneratedAt: base,
		},
		Components: cs,
	})
	if err := f.scan.Append(ctx, e); err != nil {
		t.Fatalf("Append: %v", err)
	}
	where := fmt.Sprintf("repo_id = %d", repo)
	sboms, components := snapshot(t, f.owner, "sboms", where), snapshot(t, f.owner, "components", where)
	if components == "[]" {
		t.Fatal("no components applied")
	}

	// The event ages out, as a dropped partition takes it.
	exec(t, f.owner, "DELETE FROM events WHERE key = $1", e.Key)

	res, err := store.Rebuild(ctx, f.owner, f.objects, 100, quiet)
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if res.RestoredSBOMs != 1 {
		t.Errorf("Rebuild = %+v, want one restored SBOM", res)
	}
	if got := snapshot(t, f.owner, "sboms", where); got != sboms {
		t.Errorf("sboms after restore:\n got %s\nwant %s", got, sboms)
	}
	if got := snapshot(t, f.owner, "components", where); got != components {
		t.Errorf("components after restore:\n got %s\nwant %s", got, components)
	}
}

func TestMaintain_FindingsRules(t *testing.T) {
	f := newObjectsFixture(t)
	ctx := t.Context()
	r := store.Retention{
		FindingsResolved: 400 * 24 * time.Hour, Scans: 400 * 24 * time.Hour,
		SBOMObjects: 90 * 24 * time.Hour, ScanObjects: 90 * 24 * time.Hour,
	}
	run := func(rule store.MaintenanceRule, now time.Time) int64 {
		t.Helper()
		n, err := f.scan.Maintain(ctx, rule, now, r)
		if err != nil {
			t.Fatalf("Maintain(%s): %v", rule, err)
		}
		return n
	}

	t.Run("findings-resolved", func(t *testing.T) {
		exec(t, f.owner, `INSERT INTO findings (fingerprint, repo_id, source, kind, state, first_seen_at, last_seen_at, resolved_at)
			VALUES ('old', 1, 'grype', 'vulnerability', 'resolved', $1, $1, $1),
			       ('new', 1, 'grype', 'vulnerability', 'resolved', $2, $2, $2),
			       ('open', 1, 'grype', 'vulnerability', 'open', $1, $1, NULL)`, ago(500), ago(10))
		if n := run(store.RuleFindingsResolved, maintenanceNow); n != 1 {
			t.Errorf("removed %d, want 1", n)
		}
		if got := count(t, f.owner, "SELECT count(*) FROM findings WHERE fingerprint IN ('new', 'open')"); got != 2 {
			t.Errorf("kept %d of the recent and the open finding, want 2", got)
		}
	})

	t.Run("scans", func(t *testing.T) {
		exec(t, f.owner, `INSERT INTO scans (id, repo_id, source, started_at, updated_at)
			VALUES ('old', 1, 'syft', $1, $1), ('new', 1, 'syft', $2, $2)`, ago(500), ago(10))
		if n := run(store.RuleScans, maintenanceNow); n != 1 {
			t.Errorf("removed %d, want 1", n)
		}
		if got := count(t, f.owner, "SELECT count(*) FROM scans WHERE id = 'new'"); got != 1 {
			t.Error("the recent scan is gone")
		}
	})

	// Object times are the store's clock, so the passes run as of a day
	// beyond the retention to find every object old.
	later := time.Now().Add(91 * 24 * time.Hour)

	t.Run("sbom-objects", func(t *testing.T) {
		current, err := f.objects.Put(ctx, artifacts.SBOMKey(2, "new", "syft", "cyclonedx"), []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.objects.Put(ctx, artifacts.SBOMKey(2, "old", "syft", "cyclonedx"), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		exec(t, f.owner, `INSERT INTO sboms (repo_id, source, format, object_key, sha256, generated_at)
			VALUES (2, 'syft', 'cyclonedx-json', $1, $2, now())`, current.Key, current.SHA256)

		if n := run(store.RuleSBOMObjects, time.Now()); n != 0 {
			t.Errorf("removed %d recent objects, want none", n)
		}
		if n := run(store.RuleSBOMObjects, later); n != 1 {
			t.Errorf("removed %d, want the old SBOM only", n)
		}
		if _, err := f.objects.Stat(ctx, current.Key); err != nil {
			t.Errorf("the current SBOM is gone: %v", err)
		}
	})

	t.Run("scan-objects", func(t *testing.T) {
		if _, err := f.objects.Put(ctx, artifacts.ScanKey(3, "abc", "trivy"), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if n := run(store.RuleScanObjects, time.Now()); n != 0 {
			t.Errorf("removed %d recent objects, want none", n)
		}
		if n := run(store.RuleScanObjects, later); n < 1 {
			t.Errorf("removed %d, want the old scan output", n)
		}
		for o, err := range f.objects.List(ctx, artifacts.PrefixScan) {
			if err != nil {
				t.Fatal(err)
			}
			t.Errorf("%s survived the pass", o.Key)
		}
	})
}

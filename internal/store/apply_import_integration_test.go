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
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// importKindCases are the imports kinds' rows of TestApply_EveryKind.
func importKindCases() []kindCase {
	received := func(key, id string, at time.Time, size int64) store.Event {
		return ev(store.KindImportReceived, key, at, 0, &store.ImportReceived{
			V: 1, ID: id, Source: "kc", Mode: "push", Format: "sarif", SHA256: "s", Size: size, ReceivedAt: at,
		})
	}
	applied := func(key string, at time.Time, n int, cursor string) store.Event {
		return ev(store.KindImportApplied, key, at, 305, &store.ImportApplied{
			V: 1, ID: "kc-applied", Source: "kc-a", Adapter: "osv", Mode: "pull", RepoID: 305,
			Findings: n, Cursor: cursor, AppliedAt: at,
		})
	}
	rejected := func(key string, at time.Time, reason string) store.Event {
		return ev(store.KindImportRejected, key, at, 0, &store.ImportRejected{
			V: 1, ID: "kc-rejected", Source: "kc-r", Adapter: "sarif", Mode: "push", Reason: reason, RejectedAt: at,
		})
	}
	stale := func(key string, at time.Time) store.Event {
		return ev(store.KindSourceStale, key, at, 0, &store.SourceStale{V: 1, Source: "kc-s", At: at, StaleAfter: 30 * time.Minute})
	}
	seen := ev(store.KindFindingsSynced, "kc-s/seen", setupAt, 306, &store.FindingsSynced{
		V: 1, ScanID: "kc-s", Source: "kc-s", ObservedAt: setupAt,
		Findings: []findings.Finding{{Kind: findings.KindMisconfig, RuleID: "r", Severity: findings.SeverityLow}},
	})
	return []kindCase{
		{
			name: "import.received", role: storetest.RoleScan,
			newer: received("ir/new", "kc-received", newerAt, 2),
			older: received("ir/old", "kc-received", olderAt, 1),
			views: []view{{"imports", "id = 'kc-received'"}}, want: `"size": 2`,
		},
		{
			name: "import.applied", role: storetest.RoleScan,
			setup: []store.Event{received("ia/setup", "kc-applied", setupAt, 1)},
			newer: applied("ia/new", newerAt, 5, "c-new"),
			older: applied("ia/old", olderAt, 3, "c-old"),
			views: []view{{"imports", "id = 'kc-applied'"}, {"sources", "name = 'kc-a'"}}, want: `"cursor": "c-new"`,
		},
		{
			name: "import.rejected", role: storetest.RoleScan,
			setup: []store.Event{received("ij/setup", "kc-rejected", setupAt, 1)},
			newer: rejected("ij/new", newerAt, "newer reason"),
			older: rejected("ij/old", olderAt, "older reason"),
			views: []view{{"imports", "id = 'kc-rejected'"}, {"sources", "name = 'kc-r'"}}, want: `"newer reason"`,
		},
		{
			name: "source.stale", role: storetest.RoleScan,
			setup: []store.Event{seen},
			newer: stale("st/new", newerAt),
			older: stale("st/old", olderAt),
			views: []view{{"findings", "source = 'kc-s'"}, {"sources", "name = 'kc-s'"}}, want: `"stale": true`,
		},
	}
}

// TestApply_SilentSourceDrains: a partial source that stops reporting
// has its findings labelled stale at one check and resolved, with
// reason stale, at the next; one it sees again in between stays open
// and loses the label; the source is marked stale (IMPL-0007 10.10).
func TestApply_SilentSourceDrains(t *testing.T) {
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	s := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	ctx := t.Context()
	const repo, staleAfter = 330, 14 * 24 * time.Hour
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mis := func(rule string) findings.Finding {
		return findings.Finding{Kind: findings.KindMisconfig, RuleID: rule, Severity: findings.SeverityLow}
	}
	partial := func(scan string, at time.Time, fs ...findings.Finding) []store.Event {
		return []store.Event{
			ev(
				store.KindFindingsSynced,
				"drain/"+scan,
				at,
				repo,
				&store.FindingsSynced{V: 1, ScanID: scan, Source: "osv", ObservedAt: at, Findings: fs},
			),
			ev(store.KindImportApplied, "drain/applied/"+scan, at, repo, &store.ImportApplied{
				V: 1, ID: scan, Source: "osv", Adapter: "osv", Mode: "pull", RepoID: repo, Findings: len(fs), AppliedAt: at,
			}),
		}
	}
	check := func(at time.Time) {
		t.Helper()
		c, err := s.SourceStaleCheck(ctx, "osv", at, staleAfter)
		if err != nil {
			t.Fatal(err)
		}
		if !c.Changes() {
			return
		}
		if err := s.Append(ctx, ev(store.KindSourceStale, store.SourceStaleKey("osv", at), at, 0,
			&store.SourceStale{V: 1, Source: "osv", At: at, StaleAfter: staleAfter, Labelled: c.Due})); err != nil {
			t.Fatal(err)
		}
	}
	state := func(rule string) (st string, stale bool, reason string) {
		t.Helper()
		if err := owner.QueryRow(ctx, `SELECT state, stale, coalesce(resolved_reason, '') FROM findings
			WHERE source = 'osv' AND rule_id = $1`, rule).Scan(&st, &stale, &reason); err != nil {
			t.Fatal(err)
		}
		return st, stale, reason
	}
	sourceStale := func() bool {
		t.Helper()
		var b bool
		if err := owner.QueryRow(ctx, `SELECT stale FROM sources WHERE name = 'osv'`).Scan(&b); err != nil {
			t.Fatal(err)
		}
		return b
	}

	if err := s.Append(ctx, partial("p1", t0, mis("a"), mis("b"))...); err != nil {
		t.Fatal(err)
	}
	check(t0.Add(24 * time.Hour))
	if st, stale, _ := state("a"); st != "open" || stale {
		t.Fatalf("a within stale_after: %s stale %v", st, stale)
	}

	// Past stale_after: both are labelled, still open; the source is stale.
	day15 := t0.Add(15 * 24 * time.Hour)
	check(day15)
	if st, stale, _ := state("a"); st != "open" || !stale {
		t.Fatalf("a after stale_after: %s stale %v, want open and labelled", st, stale)
	}
	if !sourceStale() {
		t.Error("the silent source is not marked stale")
	}

	// The source sees b again: it loses its label and the source is no
	// longer stale.
	if err := s.Append(ctx, partial("p2", day15.Add(time.Hour), mis("b"))...); err != nil {
		t.Fatal(err)
	}
	if _, stale, _ := state("b"); stale {
		t.Error("b, seen again, is still labelled stale")
	}
	if sourceStale() {
		t.Error("the source reported again and is still stale")
	}

	// The next check resolves a with reason stale; b stays open.
	check(day15.Add(6 * time.Hour))
	if st, stale, reason := state("a"); st != "resolved" || stale || reason != "stale" {
		t.Errorf("a = %s stale %v reason %q, want resolved with reason stale", st, stale, reason)
	}
	if st, _, _ := state("b"); st != "open" {
		t.Errorf("b = %s, want open", st)
	}

	// A partial set resolves nothing by omission.
	if n := count(t, owner, "SELECT count(*) FROM findings WHERE source = 'osv' AND state = 'resolved' AND resolved_reason IS NULL"); n != 0 {
		t.Errorf("%d findings resolved by a partial set", n)
	}
}

func TestGrants_Imports(t *testing.T) {
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	has := func(role, table, priv string) bool {
		t.Helper()
		var b bool
		if err := owner.QueryRow(t.Context(), "SELECT has_table_privilege($1, $2, $3)", role, table, priv).Scan(&b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	want := map[string]map[string]map[string]bool{
		storetest.RoleImport: {
			"events": {"INSERT": true}, "event_keys": {"SELECT": true, "INSERT": true}, "imports": {"INSERT": true},
			"store_meta": {"SELECT": true},
		},
		storetest.RoleScan: {
			"imports": {"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true},
			"sources": {"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true},
		},
		storetest.RoleWorker: {"imports": {"SELECT": true}, "sources": {"SELECT": true}},
		storetest.RoleRO:     {"imports": {"SELECT": true}, "sources": {"SELECT": true}},
	}
	tables := []string{"events", "event_keys", "imports", "sources", "store_meta", "findings", "components", "advisories", "repositories"}
	for role, byTable := range want {
		if role != storetest.RoleImport {
			tables = []string{"imports", "sources"}
		}
		for _, table := range tables {
			for _, priv := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
				if got := has(role, table, priv); got != byTable[table][priv] {
					t.Errorf("%s %s on %s = %v, want %v", role, priv, table, got, byTable[table][priv])
				}
			}
		}
	}

	// boopd_import appends import.received, and can never write a finding.
	imp := store.New(pool(t, srv.RoleDSN(storetest.RoleImport)), storetest.RoleImport, nil)
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	if err := imp.Append(t.Context(), ev(store.KindImportReceived, store.ImportReceivedKey("g1"), at, 0,
		&store.ImportReceived{V: 1, ID: "g1", Source: "ci", Mode: "push", Format: "sarif", ReceivedAt: at})); err != nil {
		t.Fatalf("boopd_import appends import.received: %v", err)
	}
	if n := count(t, owner, "SELECT count(*) FROM imports WHERE id = 'g1'"); n != 1 {
		t.Errorf("imports rows = %d, want 1", n)
	}
	if err := imp.Append(t.Context(), synced(331, "g1", at, false, vuln("x", "CVE-2026-9"))); err == nil {
		t.Error("boopd_import applied findings.synced")
	}
}

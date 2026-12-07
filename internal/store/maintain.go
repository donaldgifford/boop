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

package store

import (
	"context"
	"fmt"
	"iter"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/store/db"
)

// PartitionsAhead is how many months of events partitions maintenance
// keeps created beyond the current one.
const PartitionsAhead = 2

// Retention is how long the store keeps what (DESIGN-0004 § Retention).
// A zero or negative duration keeps everything for that rule.
type Retention struct {
	// Events is for events (a month partition at a time) and runs.
	Events time.Duration
	// DeliveryPayloads is for webhook_deliveries.payload.
	DeliveryPayloads time.Duration
	// Offboarded is for an offboarded repository's projections.
	Offboarded time.Duration

	// The findings rules (DESIGN-0006 § Retention).

	// FindingsResolved is for findings resolved before it.
	FindingsResolved time.Duration
	// Scans is for scans rows.
	Scans time.Duration
	// SBOMObjects is for SBOM objects that are no longer current.
	SBOMObjects time.Duration
	// ScanObjects is for raw scanner output and oversized findings sets.
	ScanObjects time.Duration
}

// MaintenanceRule is one retention rule StoreMaintenanceWorkflow runs.
type MaintenanceRule string

// The maintenance rules, in the order the workflow runs them.
const (
	// RulePartitions creates partitions PartitionsAhead months ahead and
	// drops those past Retention.Events.
	RulePartitions MaintenanceRule = "partitions"
	// RuleDeliveryPayloads nulls payloads past Retention.DeliveryPayloads.
	RuleDeliveryPayloads MaintenanceRule = "delivery-payloads"
	// RuleOffboarded deletes the projections of repositories offboarded
	// before Retention.Offboarded.
	RuleOffboarded MaintenanceRule = "offboarded"
	// RuleRuns deletes runs that started before Retention.Events.
	RuleRuns MaintenanceRule = "runs"

	// The findings rules, run by boopd-scan, which holds the grants and
	// the object store.

	// RuleFindingsResolved deletes findings resolved before
	// Retention.FindingsResolved.
	RuleFindingsResolved MaintenanceRule = "findings-resolved"
	// RuleScans deletes scans that started before Retention.Scans.
	RuleScans MaintenanceRule = "scans"
	// RuleSBOMObjects deletes SBOM objects older than
	// Retention.SBOMObjects that are no repository's current SBOM.
	RuleSBOMObjects MaintenanceRule = "sbom-objects"
	// RuleScanObjects deletes objects under scan/ older than
	// Retention.ScanObjects.
	RuleScanObjects MaintenanceRule = "scan-objects"
	// RuleEffects drops the purl cache's rows of an older database
	// build than the newest, matched more than PurlMatchGrace ago, and
	// effect sets computed before Retention.Scans but each repository's
	// newest (DESIGN-0009 § Computing V).
	RuleEffects MaintenanceRule = "effects"
)

// PurlMatchGrace keeps an older build's cached matches for a pass that
// is still running against it.
const PurlMatchGrace = 24 * time.Hour

// MaintenanceRules is every rule the worker runs, in order.
func MaintenanceRules() []MaintenanceRule {
	return []MaintenanceRule{RulePartitions, RuleDeliveryPayloads, RuleOffboarded, RuleRuns}
}

// FindingsMaintenanceRules is every rule boopd-scan runs, in order.
func FindingsMaintenanceRules() []MaintenanceRule {
	return []MaintenanceRule{RuleFindingsResolved, RuleScans, RuleSBOMObjects, RuleScanObjects, RuleEffects}
}

// ObjectStore is what the object rules need of the object store: an
// *artifacts.Client.
type ObjectStore interface {
	List(ctx context.Context, prefix string) iter.Seq2[artifacts.Object, error]
	Delete(ctx context.Context, key string) error
}

// Maintain runs one retention rule as of now and returns how many
// partitions or rows it removed. The cutoff is now minus the rule's
// retention; with a zero retention the rule keeps everything (only
// partitions are still created). For events the cutoff is rounded down
// to its month: a partition, the default partition's rows and the
// idempotency keys all go a whole month at a time.
func (s *Store) Maintain(ctx context.Context, rule MaintenanceRule, now time.Time, r Retention) (int64, error) {
	q := db.New(s.pool)
	switch rule {
	case RulePartitions:
		if _, err := q.EnsurePartitions(ctx, PartitionsAhead); err != nil {
			return 0, fmt.Errorf("ensure partitions: %w", err)
		}
		if r.Events <= 0 {
			return 0, nil
		}
		n, err := q.DropPartitions(ctx, monthStart(now.Add(-r.Events)))
		if err != nil {
			return 0, fmt.Errorf("drop partitions: %w", err)
		}
		return int64(n), nil
	case RuleDeliveryPayloads:
		return keep(r.DeliveryPayloads, func() (int64, error) { return q.NullDeliveryPayloads(ctx, now.Add(-r.DeliveryPayloads)) })
	case RuleOffboarded:
		return keep(r.Offboarded, func() (int64, error) { return s.deleteOffboarded(ctx, now.Add(-r.Offboarded)) })
	case RuleRuns:
		return keep(r.Events, func() (int64, error) { return q.DeleteRunsBefore(ctx, now.Add(-r.Events)) })
	case RuleFindingsResolved:
		return keep(r.FindingsResolved, func() (int64, error) {
			return q.DeleteResolvedFindingsBefore(ctx, now.Add(-r.FindingsResolved))
		})
	case RuleScans:
		return keep(r.Scans, func() (int64, error) { return q.DeleteScansBefore(ctx, now.Add(-r.Scans)) })
	case RuleSBOMObjects:
		return keep(r.SBOMObjects, func() (int64, error) {
			current, err := q.ListSBOMObjectKeys(ctx)
			if err != nil {
				return 0, fmt.Errorf("list current sboms: %w", err)
			}
			return s.deleteObjects(ctx, artifacts.PrefixSBOM, now.Add(-r.SBOMObjects), current)
		})
	case RuleScanObjects:
		return keep(r.ScanObjects, func() (int64, error) {
			return s.deleteObjects(ctx, artifacts.PrefixScan, now.Add(-r.ScanObjects), nil)
		})
	case RuleEffects:
		return maintainEffects(ctx, q, now, r)
	default:
		return 0, fmt.Errorf("unknown maintenance rule %q", rule)
	}
}

// maintainEffects is RuleEffects: the purl cache's older builds, and
// effect sets past Retention.Scans.
func maintainEffects(ctx context.Context, q *db.Queries, now time.Time, r Retention) (int64, error) {
	n, err := q.DeleteStalePurlMatches(ctx, now.Add(-PurlMatchGrace))
	if err != nil {
		return n, fmt.Errorf("purl matches: %w", err)
	}
	sets, err := keep(r.Scans, func() (int64, error) { return q.DeleteEffectSetsBefore(ctx, now.Add(-r.Scans)) })
	if err != nil {
		return n, fmt.Errorf("effect sets: %w", err)
	}
	return n + sets, nil
}

// deleteObjects deletes the objects under prefix last modified before
// cutoff, but for the keys in keep.
func (s *Store) deleteObjects(ctx context.Context, prefix string, cutoff time.Time, keep []string) (int64, error) {
	o, ok := s.objects.(ObjectStore)
	if !ok {
		return 0, fmt.Errorf("retention of %s: %w", prefix, ErrNoObjects)
	}

	kept := make(map[string]bool, len(keep))
	for _, k := range keep {
		kept[k] = true
	}

	var n int64
	for obj, err := range o.List(ctx, prefix) {
		if err != nil {
			return n, err
		}
		if !obj.LastModified.Before(cutoff) || kept[obj.Key] {
			continue
		}
		if err := o.Delete(ctx, obj.Key); err != nil {
			return n, err
		}
		n++
	}

	return n, nil
}

// monthStart is the start of t's month in UTC. Partitions drop a month at
// a time, so the default partition's rows and the idempotency keys use
// the same boundary: a kept partition never loses its events' keys.
func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// keep runs fn unless the retention keeps everything.
func keep(d time.Duration, fn func() (int64, error)) (int64, error) {
	if d <= 0 {
		return 0, nil
	}
	return fn()
}

// deleteOffboarded deletes, in one transaction, every projection row of
// the repositories offboarded before cutoff, the repositories last. A
// repository onboarded again has no offboarded_at, so it is kept. Its
// events and deliveries stay until their own retention.
func (s *Store) deleteOffboarded(ctx context.Context, cutoff time.Time) (int64, error) {
	var total int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		ids, err := q.OffboardedBefore(ctx, cutoff)
		if err != nil || len(ids) == 0 {
			return err
		}
		for _, del := range []func(context.Context, []int64) (int64, error){
			q.DeleteRunsOf, q.DeleteBranchUpdatesOf, q.DeleteDependenciesOf, q.DeletePullRequestsOf,
			q.DeleteDashboardItemsOf, q.DeleteDashboardsOf, q.DeleteRepositories,
		} {
			n, err := del(ctx, ids)
			if err != nil {
				return err
			}
			total += n
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("delete offboarded projections: %w", err)
	}
	return total, nil
}

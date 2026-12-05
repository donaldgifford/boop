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

package activities

import (
	"context"
	"errors"
	"fmt"

	"go.temporal.io/sdk/temporal"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/workflows"
)

// ErrTypeNoScanInstallation is PlanScan's non-retryable error type when
// no installation of a configured scan App reaches the repository.
const ErrTypeNoScanInstallation = workflows.ErrTypeNoScanInstallation

// PlanScan picks the installation a scan runs through: of the scan Apps'
// installations that reach the repository, the one with the most core
// requests left (IMPL-0007 OQ10). /rate_limit is free, so reading each
// costs no budget. An installation whose App is no longer configured, or
// whose read fails, is passed over; with none left PlanScan fails. The
// plan carries the scans block's timings; with no installation in the
// input it carries only those.
func (a *Activities) PlanScan(ctx context.Context, in *workflows.PlanScanInput) (*workflows.ScanPlan, error) {
	if len(in.Installations) == 0 {
		return a.scanTimings(&workflows.ScanPlan{}), nil
	}
	var best *workflows.ScanPlan
	var errs []error
	for _, inst := range in.Installations {
		app := a.cfg.App(inst.App)
		if app == nil {
			continue
		}
		api, err := a.gh.Installation(app, inst.InstallationID, a.cfg.Renovate.ConfigPaths)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		r, err := api.ReadRateLimit(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("read rate limit of %s installation %d: %w", inst.App, inst.InstallationID, err))
			continue
		}
		left := 0
		if core, ok := r.Resources[workflows.ResourceCore]; ok {
			left = core.Remaining
		}
		if best == nil || left > best.Remaining {
			best = &workflows.ScanPlan{App: inst.App, InstallationID: inst.InstallationID, Remaining: left}
		}
	}
	if best != nil {
		return a.scanTimings(best), nil
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return nil, temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("no configured scan App reaches repository %d", in.RepoID), ErrTypeNoScanInstallation, nil)
}

// scanTimings sets the plan's timings from the scans block.
func (a *Activities) scanTimings(p *workflows.ScanPlan) *workflows.ScanPlan {
	if s := a.cfg.Scans; s != nil {
		p.Settle, p.MinInterval, p.Cadence = s.Settle, s.MinInterval, s.Cadence
	}
	p.Record = a.cfg.Store.Enabled
	for _, r := range a.cfg.Runners {
		if r.Phase == config.PhaseMatch && r.DB != nil {
			p.MatchRunners = append(p.MatchRunners, r.Name)
		}
	}
	return p
}

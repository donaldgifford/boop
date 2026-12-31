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

package workflows

import "time"

// ScheduleStaleAfter is how long updates may stay held by a schedule
// before the repository is counted as stale: a day past the longest
// common schedule, a week (IMPL-0010 OQ4). A monthly schedule trips it.
const ScheduleStaleAfter = 8 * 24 * time.Hour

// EventScheduleStale is the repository_event of a repository whose
// updates have been held by a schedule for longer than
// ScheduleStaleAfter.
const EventScheduleStale = "schedule-stale"

// EventWriteFailed is the repository_event of a run that changed a
// branch or a pull request and then ended in an infrastructure error
// (IMPL-0011).
const EventWriteFailed = "write-failed"

// WriteFailedAlertAfter is how many such runs in a row are counted: one
// is usually a blip the next cadence clears, two is a repository that
// pushes and fails every time.
const WriteFailedAlertAfter = 2

// DueReasonSchedule is the recorded reason of a run scheduled on the
// schedule cadence; the cadence's own is empty.
const DueReasonSchedule = "schedule"

// Renovate's branch results for an update its schedule holds
// (lib/workers/types.ts, BranchResult; IMPL-0010 Findings).
const (
	// BranchNotScheduled is a branch not created yet because now is
	// outside its schedule.
	BranchNotScheduled = "not-scheduled"
	// BranchUpdateNotScheduled is an existing branch whose update waits
	// for its schedule.
	BranchUpdateNotScheduled = "update-not-scheduled"
)

// ScheduleHeld reports whether a run's report lists an update held by
// a Renovate schedule: the repository then runs again after the App's
// schedule cadence, so a schedule window is met (IMPL-0010).
func ScheduleHeld(tuples []UpdateTuple) bool {
	for i := range tuples {
		switch tuples[i].BranchResult {
		case BranchNotScheduled, BranchUpdateNotScheduled:
			return true
		}
	}
	return false
}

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

package assess_test

import (
	"slices"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/assess"
)

// The outcome fixtures (IMPL-0007 16.8): one per outcome, with a revert,
// a re-pin and a human fix-up commit.
func TestDecideOutcome(t *testing.T) {
	t.Parallel()
	opened := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	merged := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	lodash := assess.Update{
		PackageFile: "package.json", PackageName: "lodash", Datasource: "npm", Manager: "npm",
		UpdateType: "patch", From: "4.17.20", To: "4.17.21",
	}
	bot := assess.Push{Key: "push:bot", Login: "boop-bot[bot]", Type: "bot", Author: "boop-bot[bot]"}
	human := assess.Push{Key: "push:alice", Login: "alice", Type: "user", Author: "boop-bot[bot]"}
	// An event recorded before the author was: a user is a human.
	oldHuman := assess.Push{Key: "push:bob", Login: "bob", Type: "user"}
	otherBot := assess.Push{Key: "push:ci", Login: "fixer[bot]", Type: "bot", Author: "boop-bot[bot]"}
	run := func(key string, at time.Time, version string, updates ...assess.RunUpdate) assess.Run {
		return assess.Run{
			Key: key, StartedAt: at, Updates: updates,
			Dependencies: []assess.RunDependency{{PackageFile: "package.json", PackageName: "lodash", Version: version}},
		}
	}
	mergedPR := func(now time.Time, pushes []assess.Push, runs ...assess.Run) *assess.OutcomeInput {
		return &assess.OutcomeInput{
			State: assess.StateMerged, OpenedAt: &opened, MergedAt: &merged, StateKey: "pr:merged",
			Pushes: pushes, Updates: []assess.Update{lodash}, Runs: runs, Now: now,
		}
	}
	settled := merged.Add(assess.RevertWindow + day)
	closed := merged

	tests := []struct {
		name string
		in   *assess.OutcomeInput
		want assess.Outcome
		ok   bool
	}{
		{
			"clean, settled",
			mergedPR(settled, []assess.Push{bot}, run("run:after", merged.Add(day), "4.17.21")),
			assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: merged, Final: true, Evidence: []string{"pr:merged"}},
			true,
		},
		{
			"clean, inside the window",
			mergedPR(merged.Add(day), nil),
			assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: merged, Evidence: []string{"pr:merged"}},
			true,
		},
		{
			"fixed-up by a human commit",
			mergedPR(settled, []assess.Push{bot, human, otherBot}),
			assess.Outcome{
				Outcome: assess.OutcomeFixedUp, DecidedAt: merged, Final: true, HumanCommits: 2,
				Evidence: []string{"pr:merged", "push:alice", "push:ci"},
			},
			true,
		},
		{
			"fixed-up, actor type without an author",
			mergedPR(settled, []assess.Push{oldHuman}),
			assess.Outcome{
				Outcome: assess.OutcomeFixedUp, DecidedAt: merged, Final: true, HumanCommits: 1,
				Evidence: []string{"pr:merged", "push:bob"},
			},
			true,
		},
		{
			"reverted: back at the from version",
			mergedPR(merged.Add(3*day), nil, run("run:ok", merged.Add(day), "4.17.21"), run("run:revert", merged.Add(2*day), "4.17.20")),
			assess.Outcome{
				Outcome: assess.OutcomeReverted, DecidedAt: merged.Add(2 * day), Final: true,
				Evidence: []string{"pr:merged", "run:revert"},
			},
			true,
		},
		{
			"reverted: re-pinned below the to version",
			mergedPR(settled, []assess.Push{human}, run("run:pin", merged.Add(5*day), "4.17.19")),
			assess.Outcome{
				Outcome: assess.OutcomeReverted, DecidedAt: merged.Add(5 * day), Final: true, HumanCommits: 1,
				Evidence: []string{"pr:merged", "push:alice", "run:pin"},
			},
			true,
		},
		{
			"reverted: the same update proposed again",
			mergedPR(settled, nil, assess.Run{
				Key: "run:again", StartedAt: merged.Add(day),
				Updates: []assess.RunUpdate{{PackageFile: "package.json", PackageName: "lodash", From: "4.17.20", To: "4.17.21"}},
			}),
			assess.Outcome{
				Outcome: assess.OutcomeReverted, DecidedAt: merged.Add(day), Final: true,
				Evidence: []string{"pr:merged", "run:again"},
			},
			true,
		},
		{
			"not reverted: a run that started before the merge",
			mergedPR(settled, nil, run("run:before", merged.Add(-time.Minute), "4.17.20")),
			assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: merged, Final: true, Evidence: []string{"pr:merged"}},
			true,
		},
		{
			"not reverted: a revert after the window",
			mergedPR(settled.Add(10*day), nil, run("run:late", merged.Add(assess.RevertWindow+day), "4.17.20")),
			assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: merged, Final: true, Evidence: []string{"pr:merged"}},
			true,
		},
		{
			"not reverted: a newer version",
			mergedPR(settled, nil, run("run:newer", merged.Add(day), "4.18.0")),
			assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: merged, Final: true, Evidence: []string{"pr:merged"}},
			true,
		},
		{
			"abandoned: closed unmerged",
			&assess.OutcomeInput{State: assess.StateClosed, OpenedAt: &opened, ClosedAt: &closed, StateKey: "pr:closed", Now: settled},
			assess.Outcome{Outcome: assess.OutcomeAbandoned, DecidedAt: closed, Final: true, Evidence: []string{"pr:closed"}},
			true,
		},
		{
			"abandoned: open past 60 days",
			&assess.OutcomeInput{State: assess.StateOpen, OpenedAt: &opened, Now: opened.Add(assess.AbandonAfter + day)},
			assess.Outcome{Outcome: assess.OutcomeAbandoned, DecidedAt: opened.Add(assess.AbandonAfter)},
			true,
		},
		{
			"none: open for less",
			&assess.OutcomeInput{State: assess.StateOpen, OpenedAt: &opened, Now: opened.Add(10 * day)},
			assess.Outcome{},
			false,
		},
		{
			"none: merged without a time",
			&assess.OutcomeInput{State: assess.StateMerged, Now: settled},
			assess.Outcome{},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := assess.DecideOutcome(tt.in)
			if ok != tt.ok || !sameOutcome(&got, &tt.want) {
				t.Errorf("DecideOutcome = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func sameOutcome(a, b *assess.Outcome) bool {
	return a.Outcome == b.Outcome && a.DecidedAt.Equal(b.DecidedAt) && a.Final == b.Final &&
		a.HumanCommits == b.HumanCommits && slices.Equal(a.Evidence, b.Evidence)
}

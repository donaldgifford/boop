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

package workflows_test

import (
	"testing"

	"github.com/donaldgifford/boop/internal/workflows"
)

func TestScheduleHeld(t *testing.T) {
	t.Parallel()
	tuple := func(result string) workflows.UpdateTuple { return workflows.UpdateTuple{BranchResult: result} }
	tests := []struct {
		name   string
		tuples []workflows.UpdateTuple
		want   bool
	}{
		{"no tuples", nil, false},
		{"nothing held", []workflows.UpdateTuple{tuple("no-work"), tuple("pr-created"), tuple("done")}, false},
		{"held for approval is not a schedule", []workflows.UpdateTuple{tuple("needs-approval")}, false},
		{"limit reached is not a schedule", []workflows.UpdateTuple{tuple("branch-limit-reached")}, false},
		{"branch not created yet", []workflows.UpdateTuple{tuple("no-work"), tuple("not-scheduled")}, true},
		{"existing branch's update", []workflows.UpdateTuple{tuple("update-not-scheduled")}, true},
		{"no result", []workflows.UpdateTuple{tuple("")}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := workflows.ScheduleHeld(tt.tuples); got != tt.want {
				t.Errorf("ScheduleHeld() = %v, want %v", got, tt.want)
			}
		})
	}
}

package workflows_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/workflows"
)

func traceparent(i int) string {
	return fmt.Sprintf("00-%032x-%016x-01", i+1, i+1)
}

// Links stay distinct, and past the cap the oldest go and are counted.
func TestTraceLinks_Add(t *testing.T) {
	t.Parallel()
	var l workflows.TraceLinks
	l.Add("")
	l.Add(traceparent(0))
	l.Add(traceparent(0))
	if len(l.Parents) != 1 || l.Dropped != 0 {
		t.Fatalf("after a repeat: %+v, want one link", l)
	}
	const extra = 3
	for i := range temporal.MaxUnitLinks + extra {
		l.Add(traceparent(i))
	}
	if len(l.Parents) != temporal.MaxUnitLinks || l.Dropped != extra {
		t.Errorf("links = %d, dropped = %d, want %d and %d", len(l.Parents), l.Dropped, temporal.MaxUnitLinks, extra)
	}
	if l.Parents[0] != traceparent(extra) {
		t.Errorf("oldest kept = %s, want %s", l.Parents[0], traceparent(extra))
	}
}

// Merging assess requests keeps each sender's traceparent, also when a
// request for every repository absorbs the rest.
func TestAssessRequest_MergeLinks(t *testing.T) {
	t.Parallel()
	var r workflows.AssessRequest
	r.Merge(&workflows.AssessRequest{RepoIDs: []int64{1}, TraceParent: traceparent(0)})
	r.Merge(&workflows.AssessRequest{All: true, TraceParent: traceparent(1)})
	r.Merge(&workflows.AssessRequest{RepoIDs: []int64{2}, TraceParent: traceparent(0)})
	want := []string{traceparent(0), traceparent(1)}
	if !r.All || !slices.Equal(r.Links.Parents, want) || r.TraceParent != "" {
		t.Errorf("merged = %+v, want All with links %v", r, want)
	}
}

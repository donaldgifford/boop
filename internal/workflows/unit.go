package workflows

import (
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/temporal"
)

// Units of work a long-lived workflow traces one each (DESIGN-0014
// § One trace per unit of work). The kind names the unit's root span.
const (
	UnitRun            = "repo.run"
	UnitAssessPass     = "assess.pass"
	UnitScan           = "scan"
	UnitEffect         = "effect"
	UnitImportDocument = "import.document"
)

// UnitState is a workflow's unit bookkeeping, kept in its state and
// carried across continue-as-new: Seq numbers the next unit, Start is
// when the current one began. Both feed the unit's computed IDs and
// root span, so a replay agrees with the first execution.
type UnitState struct {
	Seq   int64     `json:",omitempty"`
	Start time.Time `json:",omitzero"`
}

// TraceLinks are the requests that asked for the next unit, as W3C
// traceparents: up to temporal.MaxUnitLinks distinct, the oldest
// dropped and counted (IMPL-0009 OQ2), so state stays small.
type TraceLinks struct {
	Parents []string `json:",omitempty"`
	Dropped int      `json:",omitempty"`
}

// Add keeps traceparent, unless it is empty or already kept.
func (l *TraceLinks) Add(traceparent string) {
	if traceparent == "" || slices.Contains(l.Parents, traceparent) {
		return
	}
	l.Parents = append(l.Parents, traceparent)
	if over := len(l.Parents) - temporal.MaxUnitLinks; over > 0 {
		l.Parents = slices.Delete(l.Parents, 0, over)
		l.Dropped += over
	}
}

// Merge adds o's links to l.
func (l *TraceLinks) Merge(o *TraceLinks) {
	for _, tp := range o.Parents {
		l.Add(tp)
	}
	l.Dropped += o.Dropped
}

// startUnit starts the next unit of kind: its own trace, with the
// requests in links linked (links may be nil). Activities scheduled
// with the returned context descend from the unit's root, which the
// returned Unit's End emits. With tracing off ctx comes back as it is
// and the Unit is nil, whose End does nothing; st is advanced either
// way.
func startUnit(ctx workflow.Context, kind string, st *UnitState, links *TraceLinks) (workflow.Context, *temporal.Unit) {
	if links == nil {
		links = &TraceLinks{}
	}
	st.Start = workflow.Now(ctx)
	uctx, u := temporal.StartUnit(ctx, kind, st.Seq, st.Start, links.Parents, links.Dropped)
	st.Seq++
	return uctx, u
}

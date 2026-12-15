package workflows

import (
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

// startUnit starts the next unit of kind: its own trace, with the
// requests in traceparents linked. Activities scheduled with the
// returned context descend from the unit's root, which the returned
// Unit's End emits. With tracing off ctx comes back as it is and the
// Unit is nil, whose End does nothing; st is advanced either way.
func startUnit(ctx workflow.Context, kind string, st *UnitState, traceparents []string) (workflow.Context, *temporal.Unit) {
	st.Start = workflow.Now(ctx)
	uctx, u := temporal.StartUnit(ctx, kind, st.Seq, st.Start, traceparents)
	st.Seq++
	return uctx, u
}

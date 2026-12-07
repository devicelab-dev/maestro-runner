package executor

import (
	"fmt"
	"sync"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

// sequenceGate applies executionOrder.continueOnFailure: false: once a flow
// of a sequence fails, the flows of that sequence that have not started are
// skipped. Flows outside the sequence are not affected.
type sequenceGate struct {
	mu     sync.Mutex
	failed map[*flow.Sequence]string // sequence -> name of its flow that failed
}

func newSequenceGate() *sequenceGate {
	return &sequenceGate{failed: make(map[*flow.Sequence]string)}
}

// record notes the outcome of a flow that ran.
func (g *sequenceGate) record(f *flow.Flow, result FlowResult) {
	if f.Sequence == nil || !f.Sequence.StopOnFailure || result.Status != report.StatusFailed {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.failed[f.Sequence]; !ok {
		g.failed[f.Sequence] = result.Name
	}
}

// skip returns the skipped result for a flow whose sequence was stopped by an
// earlier failure, and marks it skipped in the report. ok is false when the
// flow should run.
func (g *sequenceGate) skip(f *flow.Flow, detail *report.FlowDetail, indexWriter *report.IndexWriter) (result FlowResult, ok bool) {
	if f.Sequence == nil {
		return FlowResult{}, false
	}
	g.mu.Lock()
	failedName, stopped := g.failed[f.Sequence]
	g.mu.Unlock()
	if !stopped {
		return FlowResult{}, false
	}

	msg := fmt.Sprintf("not run: %q failed and executionOrder.continueOnFailure is false", failedName)
	logger.Info("flow %q %s", detail.Name, msg)
	indexWriter.UpdateFlow(detail.ID, &report.FlowUpdate{Status: report.StatusSkipped, Error: &msg})
	return FlowResult{
		ID:         detail.ID,
		Name:       detail.Name,
		SourceFile: f.SourcePath,
		Status:     report.StatusSkipped,
		Error:      msg,
	}, true
}

// sequenceFirst moves the indexes of sequenced flows to the front of order,
// in flow order (which is the listed order), keeping the rest as scheduled.
func sequenceFirst(flows []flow.Flow, order []int) []int {
	out := make([]int, 0, len(order))
	for i := range flows {
		if flows[i].Sequence != nil {
			out = append(out, i)
		}
	}
	if len(out) == 0 {
		return order
	}
	for _, i := range order {
		if flows[i].Sequence == nil {
			out = append(out, i)
		}
	}
	return out
}

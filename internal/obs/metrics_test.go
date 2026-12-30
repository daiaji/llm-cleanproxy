package obs

import (
	"testing"

	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
)

func TestMetricsRecordReportAndSnapshot(t *testing.T) {
	var m Metrics
	m.Requests.Add(2)
	m.RecordReport(3, 5, sanitize.AnomalyReport{
		ReasoningDSMLRemoved: 1,
		ContentDSMLMarkers:   2,
		SummaryGateOverflows: 1,
		SummaryGateStripped:  1,
		ReasoningVisibleTail: true,
		RemovedTags:          map[string]int{"think": 2},
	})
	s := m.Snapshot()
	if s.Requests != 2 || s.Sanitized != 1 || s.RemovedTags != 3 || s.RoutedBytes != 5 ||
		s.DSMLRemoved != 1 || s.ContentDSMLMarkers != 2 || s.SummaryGateStripped != 1 ||
		s.SummaryGateOverflows != 1 || s.ReasoningVisibleTail != 1 {
		t.Fatalf("snapshot=%+v", s)
	}
}

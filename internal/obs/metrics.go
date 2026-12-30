package obs

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
)

type Metrics struct {
	Requests             atomic.Int64
	Sanitized            atomic.Int64
	RemovedTags          atomic.Int64
	RoutedBytes          atomic.Int64
	DSMLRemoved          atomic.Int64
	ContentDSMLMarkers   atomic.Int64
	SummaryGateStripped  atomic.Int64
	SummaryGateOverflows atomic.Int64
	ReasoningVisibleTail atomic.Int64
	JSONOversize         atomic.Int64
	JSONParseErrors      atomic.Int64
	UpstreamErrors       atomic.Int64
	RequestErrors        atomic.Int64
	SSEErrors            atomic.Int64
	ActiveStreams        atomic.Int64
}

type Snapshot struct {
	Requests             int64 `json:"requests"`
	Sanitized            int64 `json:"sanitized"`
	RemovedTags          int64 `json:"removed_tags"`
	RoutedBytes          int64 `json:"routed_bytes"`
	DSMLRemoved          int64 `json:"dsml_removed"`
	ContentDSMLMarkers   int64 `json:"content_dsml_markers"`
	SummaryGateStripped  int64 `json:"summary_gate_stripped"`
	SummaryGateOverflows int64 `json:"summary_gate_overflows"`
	ReasoningVisibleTail int64 `json:"reasoning_visible_tail"`
	JSONOversize         int64 `json:"json_oversize"`
	JSONParseErrors      int64 `json:"json_parse_errors"`
	UpstreamErrors       int64 `json:"upstream_errors"`
	RequestErrors        int64 `json:"request_errors"`
	SSEErrors            int64 `json:"sse_errors"`
	ActiveStreams        int64 `json:"active_streams"`
}

func (m *Metrics) Snapshot() Snapshot {
	if m == nil {
		return Snapshot{}
	}
	return Snapshot{
		Requests:             m.Requests.Load(),
		Sanitized:            m.Sanitized.Load(),
		RemovedTags:          m.RemovedTags.Load(),
		RoutedBytes:          m.RoutedBytes.Load(),
		DSMLRemoved:          m.DSMLRemoved.Load(),
		ContentDSMLMarkers:   m.ContentDSMLMarkers.Load(),
		SummaryGateStripped:  m.SummaryGateStripped.Load(),
		SummaryGateOverflows: m.SummaryGateOverflows.Load(),
		ReasoningVisibleTail: m.ReasoningVisibleTail.Load(),
		JSONOversize:         m.JSONOversize.Load(),
		JSONParseErrors:      m.JSONParseErrors.Load(),
		UpstreamErrors:       m.UpstreamErrors.Load(),
		RequestErrors:        m.RequestErrors.Load(),
		SSEErrors:            m.SSEErrors.Load(),
		ActiveStreams:        m.ActiveStreams.Load(),
	}
}

func (m *Metrics) RecordReport(removed, routed int, rep sanitize.AnomalyReport) {
	if m == nil {
		return
	}
	if removed > 0 || routed > 0 || rep.Any() || rep.SummaryGateStripped > 0 || len(rep.RemovedTags) > 0 {
		m.Sanitized.Add(1)
	}
	m.RemovedTags.Add(int64(removed))
	m.RoutedBytes.Add(int64(routed))
	if rep.ReasoningDSMLRemoved > 0 {
		m.DSMLRemoved.Add(int64(rep.ReasoningDSMLRemoved))
	}
	if rep.ContentDSMLMarkers > 0 {
		m.ContentDSMLMarkers.Add(int64(rep.ContentDSMLMarkers))
	}
	if rep.SummaryGateStripped > 0 {
		m.SummaryGateStripped.Add(int64(rep.SummaryGateStripped))
	}
	if rep.SummaryGateOverflows > 0 {
		m.SummaryGateOverflows.Add(int64(rep.SummaryGateOverflows))
	}
	if rep.ReasoningVisibleTail {
		m.ReasoningVisibleTail.Add(1)
	}
}

func (m *Metrics) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(m.Snapshot())
	}
}

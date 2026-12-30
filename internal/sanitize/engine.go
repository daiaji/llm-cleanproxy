package sanitize

import (
	"fmt"
	"sort"
	"strings"
)

var SanitizedFields = []string{"reasoning_content", "reasoning", "content"}

var sanitizedFields = SanitizedFields

const routedReasoningKey = "\x00routed"

// Choice holds per-choice state for streaming and non-streaming field
// processing: parsers, DSML filters, content observation, and anomalies.
type Choice struct {
	cfg Config

	parsers map[string]*contentParser
	dsml    map[string]*dsmlFilter

	contentTail   string
	contentNonWS  bool
	reasoningTail string
	anomaly       AnomalyReport
}

func NewChoice(cfg Config) *Choice {
	return &Choice{
		cfg:     cfg,
		parsers: make(map[string]*contentParser),
		dsml:    make(map[string]*dsmlFilter),
	}
}

type choiceSanitizer = Choice

func newChoiceSanitizer(cfg Config) *Choice { return NewChoice(cfg) }

func (cs *Choice) parserFor(field string) *contentParser {
	p := cs.parsers[field]
	if p != nil {
		return p
	}
	if field == "content" {
		p = newContentParser(cs.cfg)
	} else {
		p = newContentParser(cs.cfg.forReasoningField())
	}
	cs.parsers[field] = p
	return p
}

func (cs *Choice) ensureDSML(key string) *dsmlFilter {
	f := cs.dsml[key]
	if f == nil {
		f = &dsmlFilter{}
		cs.dsml[key] = f
	}
	return f
}

func (cs *Choice) processReasoning(key, s string) string {
	if s == "" {
		return ""
	}
	if cs.cfg.stripDSML {
		out, removed := cs.ensureDSML(key).feed(s)
		cs.anomaly.ReasoningDSMLRemoved += removed
		s = out
	}
	if s != "" {
		cs.reasoningTail = tailKeep(cs.reasoningTail+s, 4096)
	}
	return s
}

func (cs *Choice) flushReasoningDSML(key string) string {
	if !cs.cfg.stripDSML {
		return ""
	}
	f := cs.dsml[key]
	if f == nil {
		return ""
	}
	out := f.flush()
	if out != "" {
		cs.reasoningTail = tailKeep(cs.reasoningTail+out, 4096)
	}
	return out
}

func (cs *Choice) observeContent(s string) {
	if strings.TrimSpace(s) != "" {
		cs.contentNonWS = true
	}
	combined := cs.contentTail + s
	total := countDSMLMarkers(combined)
	prev := countDSMLMarkers(cs.contentTail)
	if total > prev {
		cs.anomaly.ContentDSMLMarkers += total - prev
	}
	cs.contentTail = tailKeep(combined, 64)
}

func (cs *Choice) FeedField(field, s string) (cOut, rOut string) {
	if s == "" {
		return "", ""
	}
	p := cs.parserFor(field)
	if field == "content" {
		cOut, rOut = p.feed(s)
		if rOut != "" {
			rOut = cs.processReasoning(routedReasoningKey, rOut)
		}
		cs.observeContent(cOut)
		return cOut, rOut
	}
	cOut, _ = p.feed(s)
	cOut = cs.processReasoning(field, cOut)
	return cOut, ""
}

func (cs *Choice) feedField(field, s string) (string, string) { return cs.FeedField(field, s) }

func (cs *Choice) FlushField(field string) (cOut, rOut string) {
	p := cs.parsers[field]
	if p == nil {
		if field == "content" {
			return "", cs.flushReasoningDSML(routedReasoningKey)
		}
		return cs.flushReasoningDSML(field), ""
	}
	cOut, rOut = p.flush()
	if field == "content" {
		if rOut != "" {
			rOut = cs.processReasoning(routedReasoningKey, rOut)
		}
		rOut += cs.flushReasoningDSML(routedReasoningKey)
		cs.observeContent(cOut)
		return cOut, rOut
	}
	cOut = cs.processReasoning(field, cOut) + cs.flushReasoningDSML(field)
	return cOut, ""
}

func (cs *Choice) flushField(field string) (string, string) { return cs.FlushField(field) }

func (cs *Choice) Stats() (removed, routed int) {
	for _, p := range cs.parsers {
		removed += p.removed
		routed += p.routedBytes
	}
	removed += cs.anomaly.ReasoningDSMLRemoved
	return removed, routed
}

func (cs *Choice) stats() (int, int) { return cs.Stats() }

func (cs *Choice) Anomalies() AnomalyReport {
	rep := cs.anomaly
	var tags map[string]int
	for _, p := range cs.parsers {
		rep.SummaryGateOverflows += p.gateOverflows()
		rep.SummaryGateStripped += p.summaryGateStripped
		for k, v := range p.hitTags {
			if tags == nil {
				tags = make(map[string]int)
			}
			tags[k] += v
		}
	}
	if len(tags) > 0 {
		rep.RemovedTags = tags
	}
	if !cs.contentNonWS && hasVisibleCJKTail(cs.reasoningTail) {
		rep.ReasoningVisibleTail = true
	}
	return rep
}

func (cs *Choice) anomalies() AnomalyReport { return cs.Anomalies() }

func MergeAnomaly(dst *AnomalyReport, src AnomalyReport) {
	dst.ReasoningDSMLRemoved += src.ReasoningDSMLRemoved
	dst.ContentDSMLMarkers += src.ContentDSMLMarkers
	dst.ReasoningVisibleTail = dst.ReasoningVisibleTail || src.ReasoningVisibleTail
	dst.SummaryGateOverflows += src.SummaryGateOverflows
	dst.SummaryGateStripped += src.SummaryGateStripped
	if len(src.RemovedTags) > 0 {
		if dst.RemovedTags == nil {
			dst.RemovedTags = make(map[string]int)
		}
		for k, v := range src.RemovedTags {
			dst.RemovedTags[k] += v
		}
	}
}

func mergeAnomaly(dst *AnomalyReport, src AnomalyReport) { MergeAnomaly(dst, src) }

func FormatTagHits(tags map[string]int) string {
	if len(tags) == 0 {
		return "-"
	}
	names := make([]string, 0, len(tags))
	for name := range tags {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s:%d", name, tags[name]))
	}
	return strings.Join(parts, ",")
}

func formatTagHits(tags map[string]int) string { return FormatTagHits(tags) }

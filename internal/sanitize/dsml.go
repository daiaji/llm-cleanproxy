package sanitize

import "strings"

const maxDSMLTagLen = 256

// dsmlFilter removes DSML-tainted tag tokens from reasoning fields only.
// It buffers a trailing partial "<...>" only when it is plausibly the start
// of a DSML tag, so normal comparison operators do not stall streaming. It is
// never applied to content, where DSML tool-call envelopes may be parsed.
type dsmlFilter struct {
	buf     string
	removed int
}

func isDSMLTag(tag string) bool {
	return len(tag) >= 2 && tag[0] == '<' && tag[len(tag)-1] == '>' &&
		!strings.ContainsRune(tag[1:], '<') &&
		strings.Contains(strings.ToUpper(tag), "DSML")
}

func isPlausibleDSMLPrefix(tail string) bool {
	if len(tail) == 0 || tail[0] != '<' {
		return false
	}
	if strings.Contains(strings.ToUpper(tail), "DSML") {
		return true
	}
	rs := []rune(tail[1:])
	idx := 0
	if idx < len(rs) && rs[idx] == '/' {
		idx++
	}
	for idx < len(rs) {
		switch rs[idx] {
		case '｜', '|', '\u200b', '\u200c', '\u200d', '\ufeff', ' ', '\t':
			idx++
		default:
			goto restDone
		}
	}
restDone:
	if idx == len(rs) {
		return true
	}
	rest := string(rs[idx:])
	if len(rest) < len("DSML") && strings.HasPrefix("DSML", strings.ToUpper(rest)) {
		return true
	}
	return false
}

func (f *dsmlFilter) feed(chunk string) (string, int) {
	if chunk == "" && f.buf == "" {
		return "", 0
	}
	data := f.buf + chunk
	f.buf = ""
	var b strings.Builder
	removed := 0
	for i := 0; i < len(data); {
		if data[i] == '<' {
			if rel := strings.IndexByte(data[i:], '>'); rel >= 0 {
				tag := data[i : i+rel+1]
				if inner := strings.LastIndexByte(tag[1:], '<'); inner >= 0 {
					b.WriteString(data[i : i+1+inner])
					i += 1 + inner
					continue
				}
				if len(tag) <= maxDSMLTagLen && !strings.ContainsAny(tag, "\n\r") && isDSMLTag(tag) {
					i += len(tag)
					removed++
					continue
				}
			} else {
				tail := data[i:]
				if inner := strings.LastIndexByte(tail[1:], '<'); inner >= 0 {
					b.WriteString(tail[:1+inner])
					i += 1 + inner
					continue
				}
				if len(tail) <= maxDSMLTagLen && !strings.ContainsAny(tail, "\n\r") && isPlausibleDSMLPrefix(tail) {
					f.buf = tail
					break
				}
			}
		}
		b.WriteByte(data[i])
		i++
	}
	f.removed += removed
	return b.String(), removed
}

func (f *dsmlFilter) flush() string {
	out := f.buf
	f.buf = ""
	return out
}

func stripDSMLTags(s string) (string, int) {
	if s == "" {
		return "", 0
	}
	f := &dsmlFilter{}
	out, removed := f.feed(s)
	return out + f.flush(), removed
}

type AnomalyReport struct {
	ReasoningDSMLRemoved int
	ContentDSMLMarkers   int
	ReasoningVisibleTail bool
	SummaryGateOverflows int
	SummaryGateStripped  int
	RemovedTags          map[string]int
}

type anomalyReport = AnomalyReport

func (a AnomalyReport) Any() bool {
	return a.ReasoningDSMLRemoved > 0 || a.ContentDSMLMarkers > 0 ||
		a.ReasoningVisibleTail || a.SummaryGateOverflows > 0
}

func countDSMLMarkers(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.ToUpper(s), "DSML")
}

func hasVisibleCJKTail(s string) bool {
	if s == "" {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		han := 0
		for _, r := range line {
			if (r >= 0x4e00 && r <= 0x9fff) || (r >= 0x3400 && r <= 0x4dbf) {
				han++
			}
		}
		return han >= 10
	}
	return false
}

func tailKeep(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

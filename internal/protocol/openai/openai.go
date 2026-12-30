package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/daiaji/llm-cleanproxy/internal/jsonedit"
	"github.com/daiaji/llm-cleanproxy/internal/sanitize"
)

type objectMut struct {
	v        *jsonedit.Value
	orig     map[string]bool
	set      map[string]string
	rawSet   map[string][]byte
	del      map[string]bool
	add      map[string]string
	rawAdd   map[string][]byte
	addOrder []string
}

func newObjectMut(v *jsonedit.Value) *objectMut {
	orig := make(map[string]bool)
	for _, m := range v.Members() {
		orig[m.Key] = true
	}
	return &objectMut{
		v: v, orig: orig,
		set: make(map[string]string), rawSet: make(map[string][]byte),
		del: make(map[string]bool), add: make(map[string]string), rawAdd: make(map[string][]byte),
	}
}

func (m *objectMut) hasKey(key string) bool {
	if m.del[key] {
		return false
	}
	if _, ok := m.set[key]; ok {
		return true
	}
	if _, ok := m.rawSet[key]; ok {
		return true
	}
	if _, ok := m.add[key]; ok {
		return true
	}
	if _, ok := m.rawAdd[key]; ok {
		return true
	}
	return m.orig[key]
}

func (m *objectMut) getString(key string) (string, bool) {
	if m.del[key] {
		return "", false
	}
	if v, ok := m.set[key]; ok {
		return v, true
	}
	if v, ok := m.add[key]; ok {
		return v, true
	}
	f, ok := m.v.Field(key)
	if !ok {
		return "", false
	}
	return f.StringValue()
}

func (m *objectMut) setString(key, val string) {
	if m.orig[key] {
		m.set[key] = val
		delete(m.del, key)
		delete(m.rawSet, key)
		return
	}
	if !contains(m.addOrder, key) {
		m.addOrder = append(m.addOrder, key)
	}
	m.add[key] = val
	delete(m.rawAdd, key)
}

func (m *objectMut) setRaw(key string, raw []byte) {
	cp := append([]byte(nil), raw...)
	if m.orig[key] {
		m.rawSet[key] = cp
		delete(m.del, key)
		delete(m.set, key)
		return
	}
	if !contains(m.addOrder, key) {
		m.addOrder = append(m.addOrder, key)
	}
	m.rawAdd[key] = cp
	delete(m.add, key)
}

func (m *objectMut) delete(key string) {
	delete(m.set, key)
	delete(m.rawSet, key)
	delete(m.add, key)
	delete(m.rawAdd, key)
	if m.orig[key] {
		m.del[key] = true
	}
}

func (m *objectMut) appendString(key, extra string, newlineSep bool) {
	if extra == "" {
		return
	}
	existing, ok := m.getString(key)
	if ok && existing != "" && newlineSep && !strings.HasSuffix(existing, "\n") && !strings.HasPrefix(extra, "\n") {
		m.setString(key, existing+"\n"+extra)
		return
	}
	m.setString(key, existing+extra)
}

func (m *objectMut) changed() bool {
	return len(m.set) > 0 || len(m.rawSet) > 0 || len(m.del) > 0 || len(m.add) > 0 || len(m.rawAdd) > 0
}

func (m *objectMut) patch() ([]byte, bool, error) {
	return m.v.PatchObject(jsonedit.ObjectPatch{
		Set: m.set, SetRaw: m.rawSet, Delete: m.del,
		Add: m.add, AddRaw: m.rawAdd, AddOrder: m.addOrder,
	})
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func sanitizeMessageObject(msg *jsonedit.Value, choice *sanitize.Choice, cfg sanitize.Config) ([]byte, bool, error) {
	mut := newObjectMut(msg)
	for _, field := range sanitize.SanitizedFields {
		f, ok := msg.Field(field)
		if !ok {
			continue
		}
		s, ok := f.StringValue()
		if !ok || s == "" {
			continue
		}
		c1, r1 := choice.FeedField(field, s)
		c2, r2 := choice.FlushField(field)
		cOut := c1 + c2
		rOut := r1 + r2
		if cOut != s {
			mut.setString(field, cOut)
		}
		if rOut != "" {
			mut.appendString(cfg.ReasoningField, rOut, true)
		}
	}
	if !mut.changed() {
		return msg.Raw(), false, nil
	}
	return mut.patch()
}

// SanitizeJSONBodyReport cleans one non-streaming OpenAI-compatible JSON body.
func SanitizeJSONBodyReport(body []byte, cfg sanitize.Config) ([]byte, int, int, sanitize.AnomalyReport, error) {
	var report sanitize.AnomalyReport
	root, err := jsonedit.Parse(body)
	if err != nil {
		return body, 0, 0, report, err
	}
	if root.Kind() != jsonedit.KindObject {
		return body, 0, 0, report, nil
	}
	rawChoices, ok := root.Field("choices")
	if !ok || rawChoices.IsNull() {
		return body, 0, 0, report, nil
	}
	if rawChoices.Kind() != jsonedit.KindArray {
		return body, 0, 0, report, nil
	}
	var edits []jsonedit.Edit
	totalRemoved, totalRouted := 0, 0
	for _, ch := range rawChoices.Elems() {
		if ch.Kind() != jsonedit.KindObject {
			continue
		}
		rawMsg, ok := ch.Field("message")
		if !ok || rawMsg.IsNull() || rawMsg.Kind() != jsonedit.KindObject {
			continue
		}
		choice := sanitize.NewChoice(cfg)
		cleanedMsg, changed, err := sanitizeMessageObject(rawMsg, choice, cfg)
		if err != nil {
			return body, totalRemoved, totalRouted, report, err
		}
		if changed {
			start, end := rawMsg.Span()
			edits = append(edits, jsonedit.Edit{Start: start, End: end, Replacement: cleanedMsg})
		}
		r, ro := choice.Stats()
		totalRemoved += r
		totalRouted += ro
		sanitize.MergeAnomaly(&report, choice.Anomalies())
	}
	if len(edits) == 0 {
		return body, totalRemoved, totalRouted, report, nil
	}
	out, _, err := jsonedit.Apply(body, edits)
	if err != nil {
		return body, totalRemoved, totalRouted, report, err
	}
	return out, totalRemoved, totalRouted, report, nil
}

func SanitizeJSONBody(body []byte, cfg sanitize.Config) ([]byte, int, int, error) {
	out, removed, routed, _, err := SanitizeJSONBodyReport(body, cfg)
	return out, removed, routed, err
}

// StreamSanitizer holds per-choice state and metadata for one SSE response.
type StreamSanitizer struct {
	cfg     sanitize.Config
	choices map[int]*sanitize.Choice
	meta    map[string][]byte
}

func NewStreamSanitizer(cfg sanitize.Config) *StreamSanitizer {
	return &StreamSanitizer{
		cfg:     cfg,
		choices: make(map[int]*sanitize.Choice),
		meta:    make(map[string][]byte),
	}
}

type streamSanitizer = StreamSanitizer

func newStreamSanitizer(cfg sanitize.Config) *StreamSanitizer { return NewStreamSanitizer(cfg) }

func (ss *StreamSanitizer) choiceFor(idx int) *sanitize.Choice {
	cs := ss.choices[idx]
	if cs == nil {
		cs = sanitize.NewChoice(ss.cfg)
		ss.choices[idx] = cs
	}
	return cs
}

func (ss *StreamSanitizer) Stats() (removed, routed int) {
	for _, cs := range ss.choices {
		r, ro := cs.Stats()
		removed += r
		routed += ro
	}
	return removed, routed
}

func (ss *StreamSanitizer) stats() (int, int) { return ss.Stats() }

func (ss *StreamSanitizer) Anomalies() sanitize.AnomalyReport {
	var rep sanitize.AnomalyReport
	for _, cs := range ss.choices {
		sanitize.MergeAnomaly(&rep, cs.Anomalies())
	}
	return rep
}

func (ss *StreamSanitizer) anomalies() sanitize.AnomalyReport { return ss.Anomalies() }

// SanitizeChunk rewrites one OpenAI chat.completion.chunk JSON object. When
// nothing is modified, it returns raw untouched without re-marshaling.
func (ss *StreamSanitizer) SanitizeChunk(raw []byte) ([]byte, error) {
	return ss.sanitizeChunk(raw)
}

func (ss *StreamSanitizer) sanitizeChunk(raw []byte) ([]byte, error) {
	root, err := jsonedit.Parse(raw)
	if err != nil {
		return raw, err
	}
	if root.Kind() != jsonedit.KindObject {
		return raw, nil
	}
	for _, k := range []string{"id", "object", "created", "model"} {
		if f, ok := root.Field(k); ok {
			ss.meta[k] = append([]byte(nil), f.Raw()...)
		}
	}
	rawChoices, ok := root.Field("choices")
	if !ok || rawChoices.IsNull() {
		return raw, nil
	}
	if rawChoices.Kind() != jsonedit.KindArray {
		return raw, errors.New("choices is not an array")
	}
	var edits []jsonedit.Edit
	for pos, ch := range rawChoices.Elems() {
		if ch.Kind() != jsonedit.KindObject {
			return raw, fmt.Errorf("choice %d is not an object", pos)
		}
		idx := pos
		if f, ok := ch.Field("index"); ok {
			if n, ok := f.IntValue(); ok {
				idx = n
			}
		}
		delta, hasDelta := ch.Field("delta")
		deltaNil := !hasDelta || delta.IsNull()
		if hasDelta && !delta.IsNull() && delta.Kind() != jsonedit.KindObject {
			return raw, errors.New("delta is not an object")
		}
		finishing := false
		if f, ok := ch.Field("finish_reason"); ok {
			if s, ok := f.StringValue(); ok && s != "" {
				finishing = true
			}
		}
		if deltaNil && !finishing {
			continue
		}
		cs := ss.choices[idx]
		if cs == nil && !deltaNil {
			// Don't create state for all-null chunk fields; fields below create on demand.
		}
		choiceMut := newObjectMut(ch)
		choiceChanged := false
		var dmut *objectMut
		deltaChanged := false
		if !deltaNil {
			dm := newObjectMut(delta)
			dmWork := false
			for _, field := range sanitize.SanitizedFields {
				f, ok := delta.Field(field)
				if !ok {
					continue
				}
				s, ok := f.StringValue()
				if !ok || s == "" {
					continue
				}
				if cs == nil {
					cs = ss.choiceFor(idx)
				}
				cOut, rOut := cs.FeedField(field, s)
				if cOut == s && rOut == "" {
					continue
				}
				dmWork = true
				choiceChanged = true
				if cOut == "" && (rOut != "" || delta.MemberCount() > 1) {
					dm.delete(field)
				} else {
					dm.setString(field, cOut)
				}
				if rOut != "" {
					dm.appendString(ss.cfg.ReasoningField, rOut, false)
				}
			}
			if dmWork {
				newDelta, _, err := dm.patch()
				if err != nil {
					return raw, err
				}
				deltaChanged = true
				choiceMut.setRaw("delta", newDelta)
			}
			dmut = dm
		}
		if finishing {
			if cs == nil {
				cs = ss.choices[idx]
			}
			if cs != nil {
				if dmut == nil {
					empty, err := jsonedit.Parse([]byte("{}"))
					if err != nil {
						return raw, err
					}
					dmut = newObjectMut(empty)
				}
				for _, field := range sanitize.SanitizedFields {
					cOut, rOut := cs.FlushField(field)
					if cOut == "" && rOut == "" {
						continue
					}
					if cOut != "" {
						dmut.appendString(field, cOut, false)
						deltaChanged = true
						choiceChanged = true
					}
					if rOut != "" {
						dmut.appendString(ss.cfg.ReasoningField, rOut, false)
						deltaChanged = true
						choiceChanged = true
					}
				}
				if deltaChanged {
					newDelta, _, err := dmut.patch()
					if err != nil {
						return raw, err
					}
					choiceMut.setRaw("delta", newDelta)
				}
			}
		}
		if deltaChanged && !choiceChanged {
			// delta was already patched into choiceMut above
		}
		if choiceChanged {
			patched, changed, err := choiceMut.patch()
			if err != nil {
				return raw, err
			}
			if changed {
				start, end := ch.Span()
				edits = append(edits, jsonedit.Edit{Start: start, End: end, Replacement: patched})
			}
		}
	}
	if len(edits) == 0 {
		return raw, nil
	}
	out, _, err := jsonedit.Apply(raw, edits)
	if err != nil {
		return raw, err
	}
	return out, nil
}

// FlushAll emits still-buffered partial prefixes or leadWS as one final chunk.
func (ss *StreamSanitizer) FlushAll() []byte {
	idxs := make([]int, 0, len(ss.choices))
	for idx := range ss.choices {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	var choices []map[string]any
	for _, idx := range idxs {
		cs := ss.choices[idx]
		vals := make(map[string]string)
		order := make([]string, 0)
		appendVal := func(k, v string) {
			if v == "" {
				return
			}
			if _, ok := vals[k]; !ok {
				order = append(order, k)
			}
			vals[k] += v
		}
		for _, field := range sanitize.SanitizedFields {
			cOut, rOut := cs.FlushField(field)
			if cOut != "" {
				appendVal(field, cOut)
			}
			if rOut != "" {
				appendVal(ss.cfg.ReasoningField, rOut)
			}
		}
		if len(vals) == 0 {
			continue
		}
		delta := make(map[string]any, len(vals))
		for _, k := range order {
			delta[k] = vals[k]
		}
		choices = append(choices, map[string]any{
			"index":         idx,
			"delta":         delta,
			"finish_reason": nil,
		})
	}
	if len(choices) == 0 {
		return nil
	}
	base := make(map[string]json.RawMessage, len(ss.meta)+4)
	for k, v := range ss.meta {
		base[k] = json.RawMessage(v)
	}
	if _, ok := base["id"]; !ok {
		base["id"] = json.RawMessage(`"chatcmpl-gateway"`)
	}
	if _, ok := base["object"]; !ok {
		base["object"] = json.RawMessage(`"chat.completion.chunk"`)
	}
	if _, ok := base["created"]; !ok {
		base["created"] = json.RawMessage(fmt.Sprintf("%d", time.Now().Unix()))
	}
	if _, ok := base["model"]; !ok {
		base["model"] = json.RawMessage(`""`)
	}
	choiceRaw, err := jsonedit.MarshalNoEscape(choices)
	if err != nil {
		return nil
	}
	base["choices"] = choiceRaw
	out, err := jsonedit.MarshalNoEscape(base)
	if err != nil {
		return nil
	}
	return out
}

func (ss *StreamSanitizer) flushAll() []byte { return ss.FlushAll() }

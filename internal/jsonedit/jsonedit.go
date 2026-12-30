// Package jsonedit provides a small byte-span JSON parser and object patch
// helper. It preserves unknown fields, member order, raw value formatting and
// escaping for every member that is not explicitly replaced.
package jsonedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

type Kind byte

const (
	KindNull   Kind = 'n'
	KindBool   Kind = 'b'
	KindNumber Kind = 'd'
	KindString Kind = 's'
	KindArray  Kind = '['
	KindObject Kind = '{'
)

type Member struct {
	Key      string
	KeyStart int
	KeyEnd   int
	Value    *Value
}

type Value struct {
	data    []byte
	kind    Kind
	start   int
	end     int
	members []Member
	elems   []*Value
}

func (v *Value) Kind() Kind        { return v.kind }
func (v *Value) Raw() []byte       { return v.data[v.start:v.end] }
func (v *Value) Span() (int, int)  { return v.start, v.end }
func (v *Value) IsNull() bool      { return v.kind == KindNull }
func (v *Value) MemberCount() int  { return len(v.members) }
func (v *Value) Elems() []*Value   { return v.elems }
func (v *Value) Members() []Member { return v.members }

func (v *Value) Field(name string) (*Value, bool) {
	if v == nil || v.kind != KindObject {
		return nil, false
	}
	for i := range v.members {
		if v.members[i].Key == name {
			return v.members[i].Value, true
		}
	}
	return nil, false
}

func (v *Value) StringValue() (string, bool) {
	if v == nil || v.kind != KindString {
		return "", false
	}
	var s string
	if err := json.Unmarshal(v.Raw(), &s); err != nil {
		return "", false
	}
	return s, true
}

func (v *Value) IntValue() (int, bool) {
	if v == nil || v.kind != KindNumber {
		return 0, false
	}
	n, err := strconv.Atoi(string(v.Raw()))
	if err != nil {
		return 0, false
	}
	return n, true
}

type parser struct {
	data []byte
	pos  int
}

func Parse(data []byte) (*Value, error) {
	if !json.Valid(data) {
		return nil, errors.New("invalid json")
	}
	p := &parser{data: data}
	p.skipWS()
	v, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(data) {
		return nil, fmt.Errorf("trailing data at %d", p.pos)
	}
	return v, nil
}

func (p *parser) skipWS() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) parseValue() (*Value, error) {
	p.skipWS()
	if p.pos >= len(p.data) {
		return nil, errors.New("unexpected end")
	}
	start := p.pos
	switch p.data[p.pos] {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"':
		if err := p.scanString(); err != nil {
			return nil, err
		}
		return &Value{data: p.data, kind: KindString, start: start, end: p.pos}, nil
	case 't':
		if p.pos+4 > len(p.data) || string(p.data[p.pos:p.pos+4]) != "true" {
			return nil, errors.New("bad literal")
		}
		p.pos += 4
		return &Value{data: p.data, kind: KindBool, start: start, end: p.pos}, nil
	case 'f':
		if p.pos+5 > len(p.data) || string(p.data[p.pos:p.pos+5]) != "false" {
			return nil, errors.New("bad literal")
		}
		p.pos += 5
		return &Value{data: p.data, kind: KindBool, start: start, end: p.pos}, nil
	case 'n':
		if p.pos+4 > len(p.data) || string(p.data[p.pos:p.pos+4]) != "null" {
			return nil, errors.New("bad literal")
		}
		p.pos += 4
		return &Value{data: p.data, kind: KindNull, start: start, end: p.pos}, nil
	default:
		if p.data[p.pos] == '-' || (p.data[p.pos] >= '0' && p.data[p.pos] <= '9') {
			p.pos++
			for p.pos < len(p.data) {
				c := p.data[p.pos]
				if (c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
					p.pos++
					continue
				}
				break
			}
			return &Value{data: p.data, kind: KindNumber, start: start, end: p.pos}, nil
		}
		return nil, fmt.Errorf("unexpected byte %q at %d", p.data[p.pos], p.pos)
	}
}

func (p *parser) parseObject() (*Value, error) {
	start := p.pos
	p.pos++ // {
	v := &Value{data: p.data, kind: KindObject, start: start}
	p.skipWS()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		v.end = p.pos
		return v, nil
	}
	for {
		p.skipWS()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return nil, fmt.Errorf("expected key at %d", p.pos)
		}
		keyStart := p.pos
		if err := p.scanString(); err != nil {
			return nil, err
		}
		keyEnd := p.pos
		var key string
		if err := json.Unmarshal(p.data[keyStart:keyEnd], &key); err != nil {
			return nil, err
		}
		p.skipWS()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return nil, fmt.Errorf("expected : at %d", p.pos)
		}
		p.pos++
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		v.members = append(v.members, Member{Key: key, KeyStart: keyStart, KeyEnd: keyEnd, Value: val})
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, errors.New("unterminated object")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
			continue
		case '}':
			p.pos++
			v.end = p.pos
			return v, nil
		default:
			return nil, fmt.Errorf("expected , or } at %d", p.pos)
		}
	}
}

func (p *parser) parseArray() (*Value, error) {
	start := p.pos
	p.pos++ // [
	v := &Value{data: p.data, kind: KindArray, start: start}
	p.skipWS()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		v.end = p.pos
		return v, nil
	}
	for {
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		v.elems = append(v.elems, val)
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, errors.New("unterminated array")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
			continue
		case ']':
			p.pos++
			v.end = p.pos
			return v, nil
		default:
			return nil, fmt.Errorf("expected , or ] at %d", p.pos)
		}
	}
}

func (p *parser) scanString() error {
	if p.pos >= len(p.data) || p.data[p.pos] != '"' {
		return errors.New("expected string")
	}
	p.pos++
	for p.pos < len(p.data) {
		b := p.data[p.pos]
		if b == '\\' {
			p.pos += 2
			continue
		}
		if b == '"' {
			p.pos++
			return nil
		}
		p.pos++
	}
	return errors.New("unterminated string")
}

// ObjectPatch describes edits to one JSON object. Set replaces/adds string
// members; SetRaw replaces/adds already-encoded JSON values. Delete removes
// members. AddOrder controls the order of newly added members.
type ObjectPatch struct {
	Set      map[string]string
	SetRaw   map[string][]byte
	Delete   map[string]bool
	Add      map[string]string
	AddRaw   map[string][]byte
	AddOrder []string
}

func (v *Value) PatchObject(p ObjectPatch) ([]byte, bool, error) {
	if v == nil || v.kind != KindObject {
		return nil, false, errors.New("not a json object")
	}
	existing := make(map[string]bool, len(v.members))
	for i := range v.members {
		existing[v.members[i].Key] = true
	}
	changed := false
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	writeSep := func() {
		if !first {
			buf.WriteByte(',')
		}
		first = false
	}
	writeKey := func(rawKey []byte) {
		buf.Write(rawKey)
		buf.WriteByte(':')
	}
	writeStringValue := func(s string) error {
		b, err := QuoteString(s)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil
	}

	for i := range v.members {
		m := v.members[i]
		if p.Delete[m.Key] {
			changed = true
			continue
		}
		if rawNew, ok := p.SetRaw[m.Key]; ok {
			writeSep()
			writeKey(v.data[m.KeyStart:m.KeyEnd])
			buf.Write(rawNew)
			changed = true
			continue
		}
		if newVal, ok := p.Set[m.Key]; ok {
			if old, okOld := m.Value.StringValue(); okOld && old == newVal {
				writeSep()
				writeKey(v.data[m.KeyStart:m.KeyEnd])
				buf.Write(m.Value.Raw())
				continue
			}
			writeSep()
			writeKey(v.data[m.KeyStart:m.KeyEnd])
			if err := writeStringValue(newVal); err != nil {
				return nil, false, err
			}
			changed = true
			continue
		}
		writeSep()
		writeKey(v.data[m.KeyStart:m.KeyEnd])
		buf.Write(m.Value.Raw())
	}
	added := make(map[string]bool)
	addOne := func(k string) error {
		if added[k] || (existing[k] && !p.Delete[k]) {
			return nil
		}
		if p.Delete[k] {
			return nil
		}
		if raw, ok := p.AddRaw[k]; ok {
			writeSep()
			key, err := QuoteString(k)
			if err != nil {
				return err
			}
			writeKey(key)
			buf.Write(raw)
			added[k] = true
			changed = true
			return nil
		}
		if raw, ok := p.SetRaw[k]; ok {
			writeSep()
			key, err := QuoteString(k)
			if err != nil {
				return err
			}
			writeKey(key)
			buf.Write(raw)
			added[k] = true
			changed = true
			return nil
		}
		if val, ok := p.Add[k]; ok {
			writeSep()
			key, err := QuoteString(k)
			if err != nil {
				return err
			}
			writeKey(key)
			if err := writeStringValue(val); err != nil {
				return err
			}
			added[k] = true
			changed = true
			return nil
		}
		if val, ok := p.Set[k]; ok {
			writeSep()
			key, err := QuoteString(k)
			if err != nil {
				return err
			}
			writeKey(key)
			if err := writeStringValue(val); err != nil {
				return err
			}
			added[k] = true
			changed = true
		}
		return nil
	}
	for _, k := range p.AddOrder {
		if err := addOne(k); err != nil {
			return nil, false, err
		}
	}
	var remaining []string
	for k := range p.Add {
		if !added[k] && !existing[k] {
			remaining = append(remaining, k)
		}
	}
	for k := range p.AddRaw {
		if !added[k] && !existing[k] {
			remaining = append(remaining, k)
		}
	}
	for k := range p.Set {
		if !added[k] && !existing[k] {
			remaining = append(remaining, k)
		}
	}
	for k := range p.SetRaw {
		if !added[k] && !existing[k] {
			remaining = append(remaining, k)
		}
	}
	sort.Strings(remaining)
	for _, k := range remaining {
		if err := addOne(k); err != nil {
			return nil, false, err
		}
	}
	buf.WriteByte('}')
	if !changed {
		return v.Raw(), false, nil
	}
	return buf.Bytes(), true, nil
}

type Edit struct {
	Start       int
	End         int
	Replacement []byte
}

func Apply(data []byte, edits []Edit) ([]byte, bool, error) {
	if len(edits) == 0 {
		return data, false, nil
	}
	sorted := make([]Edit, len(edits))
	copy(sorted, edits)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	for i := range sorted {
		if sorted[i].Start < 0 || sorted[i].End < sorted[i].Start || sorted[i].End > len(data) {
			return nil, false, fmt.Errorf("invalid edit span %d:%d", sorted[i].Start, sorted[i].End)
		}
		if i > 0 && sorted[i].Start < sorted[i-1].End {
			return nil, false, errors.New("overlapping json edits")
		}
	}
	var buf bytes.Buffer
	last := 0
	for _, e := range sorted {
		buf.Write(data[last:e.Start])
		buf.Write(e.Replacement)
		last = e.End
	}
	buf.Write(data[last:])
	return buf.Bytes(), true, nil
}

func QuoteString(s string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func MarshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

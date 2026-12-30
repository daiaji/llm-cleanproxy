package jsonedit

import (
	"bytes"
	"testing"
)

func TestParseAndPatchObjectPreservesUnknownFieldsAndOrder(t *testing.T) {
	raw := []byte(`{"z":1,"message":{"unknown":{"n":1.20},"content":"old","tail":[1,2]},"a":2}`)
	root, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if root.Kind() != KindObject {
		t.Fatalf("kind=%q", root.Kind())
	}
	msg, ok := root.Field("message")
	if !ok || msg.Kind() != KindObject {
		t.Fatal("missing message")
	}
	out, changed, err := msg.PatchObject(ObjectPatch{Set: map[string]string{"content": "new<&"}})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !bytes.Contains(out, []byte(`"unknown":{"n":1.20}`)) {
		t.Fatalf("unknown field/raw number changed: %s", out)
	}
	if !bytes.Contains(out, []byte(`"tail":[1,2]`)) {
		t.Fatalf("array raw changed: %s", out)
	}
	if !bytes.Contains(out, []byte(`"content":"new<&"`)) {
		t.Fatalf("content not unescaped: %s", out)
	}
	// Apply patch to the outer document at the message span.
	start, end := msg.Span()
	replaced, _, err := Apply(raw, []Edit{{Start: start, End: end, Replacement: out}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(replaced, []byte(`{"z":1,"message":`)) || !bytes.HasSuffix(replaced, []byte(`,"a":2}`)) {
		t.Fatalf("outer formatting/order lost: %s", replaced)
	}
}

func TestPatchObjectDeleteAddAndRaw(t *testing.T) {
	root, err := Parse([]byte(`{"a":"1","b":"2"}`))
	if err != nil {
		t.Fatal(err)
	}
	out, changed, err := root.PatchObject(ObjectPatch{
		Delete:   map[string]bool{"a": true},
		Set:      map[string]string{"c": "3"},
		AddRaw:   map[string][]byte{"raw": []byte(`{"x":1}`)},
		AddOrder: []string{"c", "raw"},
	})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if string(out) != `{"b":"2","c":"3","raw":{"x":1}}` {
		t.Fatalf("out=%s", out)
	}
}

func TestNoChangeReturnsRawAndApplyRejectsOverlap(t *testing.T) {
	raw := []byte(`{"a":1}`)
	root, _ := Parse(raw)
	out, changed, err := root.PatchObject(ObjectPatch{Set: map[string]string{"a": "x"}, Delete: map[string]bool{"missing": true}})
	if err != nil || !changed || string(out) != `{"a":"x"}` {
		t.Fatalf("out=%s changed=%v err=%v", out, changed, err)
	}
	if _, _, err := Apply(raw, []Edit{{Start: 1, End: 5, Replacement: []byte("x")}, {Start: 3, End: 6, Replacement: []byte("y")}}); err == nil {
		t.Fatal("expected overlapping edit error")
	}
}

func TestParseInvalidJSON(t *testing.T) {
	for _, in := range []string{"", "{", `{"a":}`, `{"a":1}x`, `[1,]`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
}

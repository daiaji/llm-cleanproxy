package sse

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReaderMultiLineDataFieldsAndComments(t *testing.T) {
	in := ": keep comment\nid: 7\nevent: delta\ndata: {\"a\":\ndata: 1}\n\nretry: 100\ndata: next\r\n\r\n"
	r := NewReader(strings.NewReader(in), Limits{})
	var events []*Event
	for {
		ev, err := r.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	if len(events) != 2 {
		t.Fatalf("events=%d", len(events))
	}
	if !events[0].HasData || events[0].Data != "{\"a\":\n1}" {
		t.Fatalf("data=%q", events[0].Data)
	}
	if len(events[0].Fields) != 3 {
		t.Fatalf("fields=%+v", events[0].Fields)
	}
	// id/event order and values preserved, comment preserved.
	fields := events[0].Fields
	if !fields[0].Comment || fields[0].Value != " keep comment" || fields[1].Name != "id" || fields[1].Value != "7" || fields[2].Name != "event" || fields[2].Value != "delta" {
		t.Fatalf("fields=%+v", fields)
	}
	if events[1].Data != "next" || len(events[1].Fields) != 1 || events[1].Fields[0].Name != "retry" {
		t.Fatalf("second=%+v", events[1])
	}
}

func TestReaderEOFWithPendingEvent(t *testing.T) {
	r := NewReader(strings.NewReader("data: last"), Limits{})
	ev, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if ev.Data != "last" || !ev.HasData {
		t.Fatalf("ev=%+v", ev)
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("second err=%v", err)
	}
}

func TestReaderLimits(t *testing.T) {
	r := NewReader(strings.NewReader("data: 1234567890\n\n"), Limits{MaxLineBytes: 10, MaxEventBytes: 100})
	if _, err := r.Next(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("err=%v, want line too long", err)
	}
	r = NewReader(strings.NewReader("data: 1234567890\n\n"), Limits{MaxLineBytes: 100, MaxEventBytes: 8})
	if _, err := r.Next(); !errors.Is(err, ErrEventTooLong) {
		t.Fatalf("err=%v, want event too long", err)
	}
}

func TestWriteEventSplitsMultiLineData(t *testing.T) {
	var buf bytes.Buffer
	ev := &Event{
		Fields:  []Field{{Comment: true, Value: "c"}, {Name: "event", Value: "x"}, {Name: "id", Value: "1"}},
		HasData: true,
		Data:    "a\nb\n",
	}
	if err := WriteEvent(&buf, ev); err != nil {
		t.Fatal(err)
	}
	want := ":c\nevent: x\nid: 1\ndata: a\ndata: b\ndata: \n\n"
	if buf.String() != want {
		t.Fatalf("got %q want %q", buf.String(), want)
	}
	r := NewReader(strings.NewReader(buf.String()), Limits{})
	got, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if got.Data != "a\nb\n" {
		t.Fatalf("round-trip data=%q", got.Data)
	}
}

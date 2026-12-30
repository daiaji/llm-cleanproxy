// Package sse implements a bounded Server-Sent Events event reader/writer.
// It handles multi-line data, comments, unknown fields, CR/LF/CRLF line endings,
// EOF with a pending event, and explicit line/event size limits.
package sse

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	DefaultMaxLineBytes  = 1 << 20
	DefaultMaxEventBytes = 8 << 20
)

var (
	ErrLineTooLong  = errors.New("sse line exceeds maximum size")
	ErrEventTooLong = errors.New("sse event exceeds maximum size")
)

type Limits struct {
	MaxLineBytes  int
	MaxEventBytes int
}

func (l Limits) withDefaults() Limits {
	if l.MaxLineBytes <= 0 {
		l.MaxLineBytes = DefaultMaxLineBytes
	}
	if l.MaxEventBytes <= 0 {
		l.MaxEventBytes = DefaultMaxEventBytes
	}
	return l
}

type Field struct {
	Comment bool
	Name    string
	Value   string
}

// Event preserves non-data fields in order and exposes data lines joined with
// a single newline, as required by the SSE specification.
type Event struct {
	Fields  []Field
	Data    string
	HasData bool
}

type Reader struct {
	br     *bufio.Reader
	limits Limits
}

func NewReader(r io.Reader, limits Limits) *Reader {
	return &Reader{br: bufio.NewReaderSize(r, 64*1024), limits: limits.withDefaults()}
}

func (r *Reader) readLine() ([]byte, error) {
	var line []byte
	for {
		b, err := r.br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) && len(line) > 0 {
				return line, nil
			}
			return nil, err
		}
		if b == '\n' {
			return line, nil
		}
		if b == '\r' {
			next, nextErr := r.br.ReadByte()
			if nextErr == nil {
				if next != '\n' {
					if err := r.br.UnreadByte(); err != nil {
						return nil, err
					}
				}
			} else if !errors.Is(nextErr, io.EOF) {
				return nil, nextErr
			}
			return line, nil
		}
		if len(line) >= r.limits.MaxLineBytes {
			return nil, ErrLineTooLong
		}
		line = append(line, b)
	}
}

func (r *Reader) Next() (*Event, error) {
	var fields []Field
	var dataParts []string
	hasData := false
	eventSize := 0
	for {
		line, err := r.readLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(fields) > 0 || hasData {
					return &Event{Fields: fields, Data: strings.Join(dataParts, "\n"), HasData: hasData}, nil
				}
				return nil, io.EOF
			}
			return nil, err
		}
		eventSize += len(line) + 1
		if eventSize > r.limits.MaxEventBytes {
			return nil, ErrEventTooLong
		}
		if len(line) == 0 {
			if len(fields) == 0 && !hasData {
				continue
			}
			return &Event{Fields: fields, Data: strings.Join(dataParts, "\n"), HasData: hasData}, nil
		}
		if line[0] == ':' {
			fields = append(fields, Field{Comment: true, Value: string(line[1:])})
			continue
		}
		name := string(line)
		value := ""
		if idx := strings.IndexByte(string(line), ':'); idx >= 0 {
			name = string(line[:idx])
			value = string(line[idx+1:])
			if strings.HasPrefix(value, " ") {
				value = value[1:]
			}
		}
		if name == "data" {
			hasData = true
			dataParts = append(dataParts, value)
			continue
		}
		fields = append(fields, Field{Name: name, Value: value})
	}
}

func WriteEvent(w io.Writer, ev *Event) error {
	if ev == nil {
		return nil
	}
	for _, f := range ev.Fields {
		var err error
		if f.Comment {
			_, err = fmt.Fprintf(w, ":%s\n", f.Value)
		} else {
			_, err = fmt.Fprintf(w, "%s: %s\n", f.Name, f.Value)
		}
		if err != nil {
			return err
		}
	}
	if ev.HasData {
		parts := strings.Split(ev.Data, "\n")
		for _, p := range parts {
			if _, err := fmt.Fprintf(w, "data: %s\n", p); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(w, "\n")
	return err
}

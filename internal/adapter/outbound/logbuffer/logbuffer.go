// Package logbuffer keeps the last log lines in memory for the dashboard
// console (from 9router src/lib/consoleLogBuffer.js). It wraps the
// process's slog handler: every record is still written to the original
// handler and also formatted as one text line into a ring buffer that
// subscribers can stream.
package logbuffer

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// MaxLines is the default ring size (as the original's CONSOLE_LOG_CONFIG).
const MaxLines = 200

// Entry is one captured line.
type Entry struct {
	Line  string `json:"line"`
	Level string `json:"level"`
}

// Event is what subscribers receive: type "lines" or "clear".
type Event struct {
	Type  string  `json:"type"`
	Lines []Entry `json:"lines,omitempty"`
}

// Buffer is the ring plus subscribers.
type Buffer struct {
	Max int

	mu   sync.Mutex
	logs []Entry
	subs map[chan Event]struct{}
}

// New creates a buffer holding max lines (MaxLines when <= 0).
func New(max int) *Buffer {
	if max <= 0 {
		max = MaxLines
	}
	return &Buffer{Max: max, subs: map[chan Event]struct{}{}}
}

// Lines returns a copy of the buffered lines.
func (b *Buffer) Lines() []Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Entry{}, b.logs...)
}

// Clear empties the buffer and tells subscribers.
func (b *Buffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logs = nil
	b.broadcast(Event{Type: "clear"})
}

// Subscribe returns a channel of events and a cancel func. Slow readers
// lose events instead of blocking logging.
func (b *Buffer) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

func (b *Buffer) broadcast(ev Event) {
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (b *Buffer) append(e Entry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logs = append(b.logs, e)
	if over := len(b.logs) - b.Max; over > 0 {
		b.logs = b.logs[over:] // append copies them once in a while
	}
	b.broadcast(Event{Type: "lines", Lines: []Entry{e}})
}

// Handler returns an slog.Handler that writes to next and to the buffer.
func (b *Buffer) Handler(next slog.Handler) slog.Handler {
	return &handler{next: next, buf: b}
}

type handler struct {
	next  slog.Handler
	buf   *Buffer
	attrs []slog.Attr
	group string
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	h.buf.append(Entry{Line: h.format(r), Level: levelName(r.Level)})
	return h.next.Handle(ctx, r)
}

var symbols = map[string]string{"error": "❌", "warn": "⚠️ ", "info": "ℹ️ ", "debug": "🔍"}

// format writes a record the way 9router prints its lines: "[15:04:05] text",
// with a symbol for its level unless the text brings its own, then key=value.
func (h *handler) format(r slog.Record) string {
	var sb strings.Builder
	sb.WriteString("[" + r.Time.Local().Format("15:04:05") + "] ")
	if first, _ := utf8.DecodeRuneInString(r.Message); first < utf8.RuneSelf {
		sb.WriteString(symbols[levelName(r.Level)] + " ")
	}
	sb.WriteString(r.Message)
	add := func(a slog.Attr) bool {
		v := a.Value.Resolve().String()
		if v == "" || strings.ContainsAny(v, " \t\n\"=") {
			v = strconv.Quote(v)
		}
		sb.WriteString(" " + a.Key + "=" + v)
		return true
	}
	for _, a := range h.attrs {
		add(a)
	}
	r.Attrs(add)
	return sb.String()
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	c := *h
	c.next = h.next.WithAttrs(as)
	c.attrs = append(append([]slog.Attr{}, h.attrs...), as...)
	return &c
}

func (h *handler) WithGroup(name string) slog.Handler {
	c := *h
	c.next = h.next.WithGroup(name)
	c.group = name
	return &c
}

func levelName(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warn"
	case l >= slog.LevelInfo:
		return "info"
	}
	return "debug"
}

// Snapshot returns the buffered lines (for the HTTP console).
func (b *Buffer) Snapshot() any { return b.Lines() }

// Watch is Subscribe with untyped events (for the HTTP console).
func (b *Buffer) Watch() (<-chan any, func()) {
	src, cancel := b.Subscribe()
	out := make(chan any, 64)
	go func() {
		defer close(out)
		for ev := range src {
			out <- ev
		}
	}()
	return out, cancel
}

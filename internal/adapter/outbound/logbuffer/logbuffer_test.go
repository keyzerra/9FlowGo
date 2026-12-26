package logbuffer

import (
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestBufferRingAndSubscribe(t *testing.T) {
	b := New(3)
	log := slog.New(b.Handler(slog.NewTextHandler(io.Discard, nil)))
	ch, cancel := b.Subscribe()
	defer cancel()
	for i := 0; i < 5; i++ {
		log.Info("hello", "i", i)
	}
	lines := b.Lines()
	if len(lines) != 3 || !strings.Contains(lines[2].Line, "i=4") || lines[0].Level != "info" {
		t.Fatalf("lines = %+v", lines)
	}
	ev := <-ch
	if ev.Type != "lines" || !strings.Contains(ev.Lines[0].Line, "i=0") {
		t.Fatalf("event = %+v", ev)
	}
	log.With("comp", "x").Warn("w")
	if l := b.Lines()[2]; !strings.Contains(l.Line, "comp=x") || l.Level != "warn" {
		t.Fatalf("with attrs = %+v", l)
	}
	b.Clear()
	if len(b.Lines()) != 0 {
		t.Fatal("not cleared")
	}
}

// Lines read like 9router's: time, the level's symbol unless the text has one.
func TestLineFormat(t *testing.T) {
	b := New(10)
	log := slog.New(b.Handler(slog.NewTextHandler(io.Discard, nil)))
	log.Warn("proxy failed", "pool", "p 1")
	log.Error("🟢 ✗ ERROR 400 · a/b · 3ms\n    [400]: bad")
	l := b.Lines()
	if got := l[0].Line[11:]; got != `⚠️  proxy failed pool="p 1"` || l[0].Line[0] != '[' {
		t.Fatalf("%q", l[0].Line)
	}
	if got := l[1].Line[11:]; got != "🟢 ✗ ERROR 400 · a/b · 3ms\n    [400]: bad" || l[1].Level != "error" {
		t.Fatalf("%q", l[1].Line)
	}
}

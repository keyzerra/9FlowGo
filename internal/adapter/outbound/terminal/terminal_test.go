//go:build !windows

package terminal

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type page struct {
	mu        sync.Mutex
	old, live bytes.Buffer
	code      int
	err       error
	done      chan struct{}
}

func attach(ctx context.Context, s *Session) *page {
	p := &page{done: make(chan struct{})}
	add := func(to *bytes.Buffer) func([]byte) error {
		return func(b []byte) error { p.mu.Lock(); defer p.mu.Unlock(); to.Write(b); return nil }
	}
	go func() { defer close(p.done); p.code, p.err = s.Attach(ctx, add(&p.old), add(&p.live)) }()
	return p
}

func (p *page) wait(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		p.mu.Lock()
		got := p.live.String()
		p.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", want, got)
		}
	}
}

func open(t *testing.T) (*Manager, *Session) {
	t.Helper()
	m := &Manager{Shell: "sh", Dir: t.TempDir()}
	t.Cleanup(m.CloseAll)
	i, err := m.Open(90, 20)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Get(i.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m, s
}

func TestShellSurvivesItsPage(t *testing.T) {
	t.Setenv("API_KEY_SECRET", "hidden")
	m, s := open(t)
	ctx, leave := context.WithCancel(context.Background())
	first := attach(ctx, s)
	_ = s.Write([]byte("stty size; echo secret=[$API_KEY_SECRET] $((40+2))\n"))
	first.wait(t, "20 90")
	first.wait(t, "secret=[] 42")
	leave()
	<-first.done

	if err := s.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	second := attach(context.Background(), s)
	_ = s.Write([]byte("stty size\n"))
	second.wait(t, "30 100")
	if second.mu.Lock(); !strings.Contains(second.old.String(), "secret=[] 42") || strings.Contains(second.live.String(), "secret=") {
		t.Errorf("replay %q, live %q", second.old.String(), second.live.String())
	}
	second.mu.Unlock()

	// A newer page takes over.
	third := attach(context.Background(), s)
	<-second.done
	if !errors.Is(second.err, context.Canceled) {
		t.Errorf("replaced page: %v", second.err)
	}
	_ = s.Write([]byte("exit 3\n"))
	<-third.done
	if third.err != nil || third.code != 3 || len(m.List()) != 0 {
		t.Errorf("exit = %d, %v; open %v", third.code, third.err, m.List())
	}
}

func TestCloseEndsJobsAndLimit(t *testing.T) {
	m, s := open(t)
	p := attach(context.Background(), s)
	_ = s.Write([]byte("sleep 300\n"))
	p.wait(t, "sleep 300")
	for len(m.List()) < MaxSessions {
		if _, err := m.Open(80, 24); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Open(80, 24); !errors.Is(err, ErrTooMany) {
		t.Errorf("over the limit: %v", err)
	}
	if err := m.Close(s.ID); err != nil {
		t.Fatal(err)
	}
	<-p.done
	if slices.ContainsFunc(m.List(), func(i Info) bool { return i.ID == s.ID }) {
		t.Error("closed shell still listed")
	}
	m.CloseAll()
	if _, err := m.Open(80, 24); err == nil || len(m.List()) != 0 {
		t.Errorf("after CloseAll: %v, %v", err, m.List())
	}
}

func TestPasswordPrompt(t *testing.T) {
	_, s := open(t)
	p := attach(context.Background(), s)
	_ = s.Write([]byte("stty -echo; echo as''k; read x; stty echo; echo do''ne\n"))
	p.wait(t, "ask")
	if !s.ReadsSecret() {
		t.Error("password prompt not noticed")
	}
	_ = s.Write([]byte("hunter2\n"))
	p.wait(t, "done")
	if s.ReadsSecret() {
		t.Error("still asking")
	}
}

func TestScrollbackIsBounded(t *testing.T) {
	s := &Session{changed: make(chan struct{}), done: make(chan struct{})}
	line := []byte(strings.Repeat("x", 99) + "\n")
	for range 10_000 {
		s.add(line)
	}
	if len(s.buf) > maxScrollback*5/4+len(line) || s.start+int64(len(s.buf)) != 1_000_000 || len(s.buf)%100 != 0 {
		t.Errorf("kept %d from %d", len(s.buf), s.start)
	}
}

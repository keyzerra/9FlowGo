package terminal

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type screen struct {
	mu   sync.Mutex
	b    bytes.Buffer
	code int
	err  error
	done chan struct{}
}

func show(s *Session) *screen {
	p := &screen{done: make(chan struct{})}
	add := func(b []byte) error { p.mu.Lock(); defer p.mu.Unlock(); p.b.Write(b); return nil }
	go func() { defer close(p.done); p.code, p.err = s.Attach(context.Background(), add, add) }()
	return p
}

func (p *screen) wait(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		p.mu.Lock()
		got := p.b.String()
		p.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", want, got)
		}
	}
}

func openShell(t *testing.T, name string) (*Manager, *Session) {
	t.Helper()
	m := &Manager{Shell: name, Dir: t.TempDir()}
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

func TestCommandPrompt(t *testing.T) {
	t.Setenv("API_KEY_SECRET", "hidden")
	m, s := openShell(t, "cmd.exe")
	if s.Shell != "cmd" {
		t.Errorf("called %q", s.Shell)
	}
	p := show(s)
	_ = s.Write([]byte("echo do^ne=[%API_KEY_SECRET%]\r"))
	p.wait(t, "done=[%API_KEY_SECRET%]") // unset: cmd leaves the name as it is
	if err := s.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	// Ctrl+C ends what runs, not the shell.
	_ = s.Write([]byte("ping -n 200 127.0.0.1\r"))
	p.wait(t, "TTL=")
	_ = s.Write([]byte{3})
	time.Sleep(time.Second) // it drops what was typed before
	_ = s.Write([]byte("echo st^ill here\r"))
	p.wait(t, "still here")
	_ = s.Write([]byte("exit 3\r"))
	select {
	case <-p.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the shell does not end")
	}
	if p.err != nil || p.code != 3 || len(m.List()) != 0 {
		t.Errorf("exit = %d, %v; open %v", p.code, p.err, m.List())
	}
	if err := s.Resize(80, 24); err == nil {
		t.Error("a closed console was resized")
	}
}

func TestPowerShellAndClosing(t *testing.T) {
	m, s := openShell(t, "powershell.exe")
	p := show(s)
	_ = s.Write([]byte("Write-Output \"sum=$(40+2)\"\r"))
	p.wait(t, "sum=42")
	for len(m.List()) < 3 {
		if _, err := m.Open(80, 24); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Close(s.ID); err != nil {
		t.Fatal(err)
	}
	<-p.done
	if _, err := m.Get(s.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("closed shell: %v", err)
	}
	m.CloseAll()
	if _, err := m.Open(80, 24); err == nil || len(m.List()) != 0 {
		t.Errorf("after CloseAll: %v, %v", err, m.List())
	}
}

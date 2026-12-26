package version

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

type countingSource struct {
	v string
	n int
}

func (s *countingSource) Latest(context.Context) (string, error) { s.n++; return s.v, nil }

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"v1.2.3", "1.2.3", 0}, {"1.10.0", "1.9.9", 1}, {"0.9", "0.9.1", -1}, {"2.0.0-rc1", "1.99.0", 1}, {"0.1.0", "0.1.0-rc1", 1}, {"0.1.0-rc2", "0.1.0", -1}, {"v0.1.0-rc1", "0.1.0-rc2", 0}} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestInfoCachesLookup(t *testing.T) {
	clk := &fixedClock{t: time.Unix(0, 0)}
	src := &countingSource{v: "v1.1.0"}
	s := &Service{Current: "1.0.0", Source: src, Clock: clk}
	if i := s.Info(context.Background()); !i.HasUpdate || i.LatestVersion != "v1.1.0" {
		t.Fatalf("%+v", i)
	}
	s.Info(context.Background())
	if src.n != 1 {
		t.Fatalf("lookup must be cached, got %d calls", src.n)
	}
	clk.t = clk.t.Add(2 * time.Hour)
	s.Info(context.Background())
	if src.n != 2 {
		t.Fatal("cache must expire")
	}
	if i := (&Service{Current: "dev"}).Info(context.Background()); i.HasUpdate {
		t.Fatal("no source: no update")
	}
}

type offline struct{ n int }

func (s *offline) Latest(context.Context) (string, error) { s.n++; return "", errors.New("offline") }

type fakeUpdater struct{ ready bool }

func (fakeUpdater) Apply(context.Context, string, func(string)) (string, error) { return "2.0.0", nil }
func (fakeUpdater) Signed() bool                                                { return false }
func (u fakeUpdater) Ready() bool                                               { return u.ready }

// Without a network each page would otherwise wait for the check again.
func TestFailedLookupIsNotRepeated(t *testing.T) {
	clk, src := &fixedClock{t: time.Unix(0, 0)}, &offline{}
	s := &Service{Current: "1.0.0", Source: src, Clock: clk}
	for range 3 {
		if s.Info(context.Background()).HasUpdate {
			t.Fatal("update out of nothing")
		}
	}
	if src.n != 1 {
		t.Errorf("%d lookups", src.n)
	}
	clk.t = clk.t.Add(2 * time.Hour)
	if s.Info(context.Background()); src.n != 2 {
		t.Error("never looked again")
	}
}

func TestUpdateRestartsOnlyWhenAsked(t *testing.T) {
	restarted := make(chan struct{}, 2)
	s := &Service{Current: "1.0.0", Updater: fakeUpdater{ready: true}, Restart: func() { restarted <- struct{}{} }}
	if v, err := s.Update(context.Background(), false, func(string) {}); v != "2.0.0" || err != nil {
		t.Fatal(v, err)
	}
	select {
	case <-restarted:
		t.Error("restarted")
	case <-time.After(700 * time.Millisecond):
	}
	_, _ = s.Update(context.Background(), true, func(string) {})
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Error("not restarted")
	}
	if !s.Info(context.Background()).CanSelfUpdate || (&Service{Updater: fakeUpdater{}}).Info(context.Background()).CanSelfUpdate {
		t.Error("CanSelfUpdate does not follow Ready")
	}
}

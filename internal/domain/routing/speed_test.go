package routing

import (
	"slices"
	"testing"
	"time"
)

func TestSpeedsOrder(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, m := NewSpeeds(), []string{"a", "b", "c"}
	want := func(what, current string, try bool, want ...string) {
		t.Helper()
		if got := s.Order(m, m, current, try, now); !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}
	// Nothing measured: each new conversation tries another member, once.
	want("try a", "", true, "a", "b", "c")
	want("try b", "", true, "b", "a", "c")
	want("in a conversation", "a", true, "a", "b", "c")
	want("try c", "", true, "c", "a", "b")
	want("all tried", "", true, "a", "b", "c")

	// a starts soonest but writes slowly: 0.2 + 300×0.05 s. b: 1 + 300×0.01 s.
	s.Add("a", SpeedSample{First: 200 * time.Millisecond, Total: 5200 * time.Millisecond, Tokens: 100}, now)
	s.Add("b", SpeedSample{First: time.Second, Total: 2 * time.Second, Tokens: 100}, now)
	if v, ok := s.Time("b"); !ok || v.Round(time.Millisecond) != 4*time.Second {
		t.Fatalf("time of b: %v %v", v, ok)
	}
	want("fastest", "", true, "b", "a", "c")
	want("far slower: the conversation moves", "a", true, "b", "a", "c")

	// An answer in one piece: 6 s for 300 tokens. Not half as fast, so it stays.
	s.Add("c", SpeedSample{Total: 6 * time.Second, Tokens: 300}, now)
	want("a little slower: it stays", "c", true, "c", "b", "a")

	// Streams replace what one-piece answers told, and those no longer count.
	x := NewSpeeds()
	x.Add("x", SpeedSample{Total: 9 * time.Second, Tokens: 300}, now)
	x.Add("x", SpeedSample{First: time.Second, Total: 2 * time.Second, Tokens: 100}, now)
	x.Add("x", SpeedSample{Total: 9 * time.Second, Tokens: 300}, now)
	if v, _ := x.Time("x"); v.Round(time.Millisecond) != 4*time.Second {
		t.Fatalf("stream after one piece: %v", v)
	}

	s.Failed("b", now)
	want("failed", "", true, "c", "a", "b")
	want("the conversation's model failed", "b", true, "c", "a", "b")
	now = now.Add(2 * time.Minute)
	want("rested", "", true, "b", "c", "a")

	now = now.Add(2 * time.Hour)
	want("no trial when not allowed", "", false, "b", "c", "a")
	want("old measurement", "", true, "a", "b", "c")
}

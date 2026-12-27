package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWhileBusy(t *testing.T) {
	inUse, other := errors.New("in use"), errors.New("other")
	busy := func(err error) bool { return err == inUse }
	for _, c := range []struct {
		name  string
		fails int // how often it is in use first
		then  error
		want  error
		calls int
	}{
		{"free", 0, nil, nil, 1},
		{"free after a while", 3, nil, nil, 4},
		{"another error", 1, other, other, 2},
		{"in use for good", 1000, nil, inUse, renameTries},
	} {
		calls := 0
		err := whileBusy(func() error {
			if calls++; calls <= c.fails {
				return inUse
			}
			return c.then
		}, busy, 0)
		if err != c.want || calls != c.calls {
			t.Errorf("%s: %v after %d calls, want %v after %d", c.name, err, calls, c.want, c.calls)
		}
	}
}

func TestMoveAside(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "app.exe")
	for p, text := range map[string]string{exe: "new", exe + ".old": "left over"} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := MoveAside(exe)
	if b, _ := os.ReadFile(old); err != nil || string(b) != "new" {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := os.Stat(exe); !os.IsNotExist(err) {
		t.Fatal("the program is still there")
	}
}

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseTools(t *testing.T) {
	if ids, _ := parseTools(""); len(ids) != 1 || ids[0] != "claude" {
		t.Fatalf("default: %v", ids)
	}
	if ids, err := parseTools("Claude, codex"); err != nil || len(ids) != 2 {
		t.Fatalf("list: %v %v", ids, err)
	}
	if _, err := parseTools("nope"); err == nil {
		t.Fatal("unknown tool rejected")
	}
}

func TestNewClient(t *testing.T) {
	c, err := NewClient("http://h:20128/v1/", "")
	if err != nil || c.Base != "http://h:20128" {
		t.Fatalf("base: %q %v", c.Base, err)
	}
	for _, bad := range []string{"ftp://h", "http://u:p@h", "h:1"} {
		if _, err := NewClient(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMask(t *testing.T) {
	if m := mask("sk-1234567890abcdef"); strings.Contains(m, "567890") {
		t.Fatalf("key not masked: %s", m)
	}
}

func TestConnectNeedsServer(t *testing.T) {
	var out bytes.Buffer
	if err := Connect([]string{"--tools", "claude"}, nil, &out); err == nil {
		t.Fatal("missing server URL is an error")
	}
}

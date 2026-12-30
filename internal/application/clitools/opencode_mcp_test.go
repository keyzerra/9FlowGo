package clitools

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

const (
	ocJSON  = "/h/.config/opencode/opencode.json"
	ocJSONC = "/h/.config/opencode/opencode.jsonc"
)

func TestOpenCodeMCP(t *testing.T) {
	s, f := newSvc()
	names := func() string {
		t.Helper()
		list, err := s.OpenCodeMCPs()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range list {
			n := m.Name
			if !m.Enabled {
				n += "(off)"
			}
			if m.Locked {
				n += "(locked)"
			}
			out = append(out, n)
		}
		return strings.Join(out, " ")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	file := func(path, want string) {
		t.Helper()
		got, err := parseObject(f.m[path])
		must(err)
		o, err := parseObject([]byte(want))
		must(err)
		if !reflect.DeepEqual(got, o) {
			t.Fatalf("%s:\n%s\nwant\n%s", path, f.m[path], encode(o))
		}
	}

	// Without a config: the form every version reads, 1.0 included.
	if got := names(); got != "" {
		t.Fatalf("nothing yet: %s", got)
	}
	must(s.AddOpenCodeMCP(OpenCodeMCPInput{Name: "ctx", URL: "https://mcp.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer {env:KEY}"}}))
	must(s.AddOpenCodeMCP(OpenCodeMCPInput{Name: "files", Command: `npx -y "@scope/files" 'C:\My Files' ""`, Environment: map[string]string{"LOG": "info"}}))
	file(ocJSON, `{"mcp":{"ctx":{"type":"remote","url":"https://mcp.example.com/mcp","headers":{"Authorization":"Bearer {env:KEY}"},"enabled":true},
		"files":{"type":"local","command":["npx","-y","@scope/files","C:\\My Files",""],"environment":{"LOG":"info"},"enabled":true}}}`)
	must(s.SetOpenCodeMCP("ctx", false))
	if got := names(); got != "ctx(off) files" {
		t.Fatal(got)
	}
	list, _ := s.OpenCodeMCPs()
	if !reflect.DeepEqual(list[0].Secrets, []string{"Authorization"}) || strings.Contains(list[0].URL, "KEY") {
		t.Fatalf("only the names of secrets leave: %+v", list[0])
	}

	// A config of version 2 keeps its form, and everything else in it.
	f.m[ocJSON] = []byte(`{"model":"x/y","mcp":{"timeout":{"startup":5},"servers":{"a":{"type":"remote","url":"https://a.example/mcp?key=secret"}}},"provider":{"p":{}}}`)
	must(s.AddOpenCodeMCP(OpenCodeMCPInput{Name: "b", Command: "b-mcp"}))
	must(s.SetOpenCodeMCP("a", false))
	file(ocJSON, `{"model":"x/y","mcp":{"timeout":{"startup":5},"servers":{"a":{"type":"remote","url":"https://a.example/mcp?key=secret","disabled":true},"b":{"type":"local","command":["b-mcp"]}}},"provider":{"p":{}}}`)
	if list, _ = s.OpenCodeMCPs(); list[0].URL != "https://a.example/mcp?…" || list[0].Enabled {
		t.Fatalf("%+v", list[0])
	}
	must(s.SetOpenCodeMCP("a", true))
	must(s.RemoveOpenCodeMCP("b"))
	must(s.RemoveOpenCodeMCP("a"))
	file(ocJSON, `{"model":"x/y","mcp":{"timeout":{"startup":5}},"provider":{"p":{}}}`)

	// Both files count. One with comments is shown, not rewritten.
	f.m[ocJSON] = []byte(`{"mcp":{"one":{"type":"remote","url":"https://one.example"},"servers":{"type":"remote","url":"https://odd.example"}}}`)
	jsonc := `{
  // mine: "https://not.a/comment"
  "mcp": {"two": {"type": "remote", "url": "https://two.example/a//b", /* off */ "enabled": false},},
}`
	f.m[ocJSONC] = []byte(jsonc)
	if got := names(); got != "one servers two(off)(locked)" {
		t.Fatal(got)
	}
	for _, err := range []error{s.SetOpenCodeMCP("two", true), s.RemoveOpenCodeMCP("two")} {
		if !errors.Is(err, shared.ErrInvalid) || string(f.m[ocJSONC]) != jsonc {
			t.Fatalf("comments must stay: %v\n%s", err, f.m[ocJSONC])
		}
	}
	must(s.RemoveOpenCodeMCP("one"))
	must(s.RemoveOpenCodeMCP("servers"))
	file(ocJSON, `{}`)

	for what, in := range map[string]OpenCodeMCPInput{
		"taken":        {Name: "two", URL: "https://x.example"},
		"reserved":     {Name: "servers", URL: "https://x.example"},
		"bad name":     {Name: "a b", URL: "https://x.example"},
		"no target":    {Name: "x"},
		"two targets":  {Name: "x", URL: "https://x.example", Command: "x"},
		"not a URL":    {Name: "x", URL: "file:///etc/passwd"},
		"open quote":   {Name: "x", Command: `npx "x`},
		"empty":        {Name: "x", Command: `""`},
		"line break":   {Name: "x", Command: "a\nb"},
		"bad header":   {Name: "x", URL: "https://x.example", Headers: map[string]string{"A": "b\r\nC: d"}},
		"bad variable": {Name: "x", Command: "x", Environment: map[string]string{"A-B": "1"}},
	} {
		if err := s.AddOpenCodeMCP(in); !errors.Is(err, shared.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := s.SetOpenCodeMCP("ghost", true); !errors.Is(err, shared.ErrNotFound) {
		t.Fatal(err)
	}
	file(ocJSON, `{}`)

	f.m[ocJSON] = []byte(`{"mcp":`)
	if err := s.AddOpenCodeMCP(OpenCodeMCPInput{Name: "x", Command: "x"}); !errors.Is(err, shared.ErrInvalid) || string(f.m[ocJSON]) != `{"mcp":` {
		t.Fatalf("a broken file must stay as it is: %v", err)
	}
}

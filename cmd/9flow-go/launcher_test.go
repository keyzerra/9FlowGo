package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestListenOptions(t *testing.T) {
	for _, k := range []string{"PORT", "HOSTNAME", hostChosen} {
		t.Setenv(k, "")
	}
	rest, err := listenOptions([]string{"-p", "20200", "--host=0.0.0.0", "serve", "-p", "1"})
	if err != nil || !slices.Equal(rest, []string{"serve", "-p", "1"}) || os.Getenv("PORT") != "20200" || os.Getenv("HOSTNAME") != "0.0.0.0" {
		t.Errorf("rest %v, port %q, host %q, %v", rest, os.Getenv("PORT"), os.Getenv("HOSTNAME"), err)
	}
	for _, bad := range [][]string{{"-p"}, {"--port", "abc"}, {"--port=70000"}, {"--host="}} {
		if _, err := listenOptions(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// Asking a command for help must never run it.
func TestCommandOptions(t *testing.T) {
	for _, k := range []string{"PORT", "HOSTNAME", hostChosen} {
		t.Setenv(k, "")
	}
	for _, cmd := range []string{"serve", "tray", "reset-password", "autostart", "xai"} {
		for _, h := range []string{"-h", "--help", "help"} {
			if got, err := commandOptions([]string{cmd, h}); err != nil || !slices.Equal(got, []string{"help"}) {
				t.Errorf("%s %s = %v, %v", cmd, h, got, err)
			}
		}
	}
	for _, same := range [][]string{nil, {"serve"}, {"reset-password"}, {"autostart", "enable"}, {"xai", "video", "--help"}, {"connect", "--help"}, {"show", "claude"}} {
		if got, err := commandOptions(same); err != nil || !slices.Equal(got, same) {
			t.Errorf("%v = %v, %v", same, got, err)
		}
	}
	for _, bad := range [][]string{{"reset-password", "now"}, {"reset-password", "--port", "1"}, {"serve", "--prot", "1"}, {"serve", "-p"}, {"tray", "x"}} {
		if got, err := commandOptions(bad); err == nil {
			t.Errorf("%v accepted as %v", bad, got)
		}
	}
	if got, err := commandOptions([]string{"serve", "--port", "20200"}); err != nil || !slices.Equal(got, []string{"serve"}) || os.Getenv("PORT") != "20200" {
		t.Errorf("serve --port: %v, %v, port %q", got, err, os.Getenv("PORT"))
	}
}

func TestListenHost(t *testing.T) {
	name, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("COMPUTERNAME", "DESKTOP-1")
	for _, c := range []struct{ host, chosen, want string }{
		{"", "", "127.0.0.1"}, {"0.0.0.0", "", "0.0.0.0"}, {"192.168.0.5", "", "192.168.0.5"}, {"other.example", "", "other.example"},
		{name, "", "127.0.0.1"}, {strings.ToUpper(name), "", "127.0.0.1"}, {"desktop-1", "", "127.0.0.1"}, {"desktop-1.lan", "", "127.0.0.1"},
		{name, name, name}, {name, "0.0.0.0", "127.0.0.1"},
	} {
		t.Setenv("HOSTNAME", c.host)
		t.Setenv(hostChosen, c.chosen)
		if got := listenHost(); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	t.Setenv("HOSTNAME", "")
	t.Setenv(hostChosen, "")
	if _, err := listenOptions([]string{"--host", name}); err != nil || listenHost() != name {
		t.Errorf("--host %s = %s, %v", name, listenHost(), err)
	}
}

func TestLocalURL(t *testing.T) {
	for addr, want := range map[string]string{"0.0.0.0:1": "http://127.0.0.1:1", ":2": "http://127.0.0.1:2", "127.0.0.1:3": "http://127.0.0.1:3", "10.0.0.5:4": "http://10.0.0.5:4", "[::1]:5": "http://[::1]:5"} {
		if got := localURL(addr); got != want {
			t.Errorf("%s = %s, want %s", addr, got, want)
		}
	}
}

func TestProbe(t *testing.T) {
	answer := `{"status":"ok"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
	addr := strings.TrimPrefix(srv.URL, "http://")
	if found, busy := probe(addr, srv.URL); found || !busy {
		t.Errorf("another program: found %v, busy %v", found, busy)
	}
	answer = `{"status":"ok","app":"9flow-go"}`
	if found, _ := probe(addr, srv.URL); !found {
		t.Error("9FlowGo not found")
	}
	srv.Close()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr = ln.Addr().String()
	_ = ln.Close()
	if found, busy := probe(addr, "http://"+addr); found || busy {
		t.Errorf("free port: found %v, busy %v", found, busy)
	}
}

func TestTail(t *testing.T) {
	var l tail
	for range 1000 {
		_, _ = l.Write([]byte("old line\n"))
	}
	_, _ = l.Write([]byte("last\n"))
	if s := l.String(); !strings.HasSuffix(s, "last") || strings.Count(s, "\n") != 11 {
		t.Errorf("tail = %q", s)
	}
}

func TestUpdateURLs(t *testing.T) {
	for _, c := range []struct{ version, check, manifest, wantCheck, wantManifest string }{
		{"0.1.0", "", "", updateManifest, updateManifest},
		{"dev", "", "", "", ""},
		{"0.1.0", "off", "", "", ""},
		{"0.1.0", "off", "https://x/m", "", ""},
		{"0.1.0", "https://x/v", "", "https://x/v", ""},
		{"dev", "", "https://x/m", "https://x/m", "https://x/m"},
	} {
		env := map[string]string{"UPDATE_CHECK_URL": c.check, "UPDATE_MANIFEST_URL": c.manifest}
		if check, manifest := updateURLs(c.version, func(k string) string { return env[k] }); check != c.wantCheck || manifest != c.wantManifest {
			t.Errorf("%+v = %q, %q", c, check, manifest)
		}
	}
}

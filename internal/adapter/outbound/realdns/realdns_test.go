package realdns

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
)

func TestLookupAndBypass(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	var queries atomic.Int32
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			queries.Add(1)
			a := append([]byte{}, buf[:n]...)
			a[2], a[3], a[7] = 0x81, 0x80, 2
			a = append(a, 0xc0, 12, 0, 5, 0, 1, 0, 0, 0, 9, 0, 4, 1, 'x', 0xc0, 12) // CNAME
			a = append(a, 1, 'x', 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 9, 0, 4, 192, 0, 2, 7)
			_, _ = pc.WriteTo(a, from)
		}
	}()
	r := &Resolver{Servers: []string{pc.LocalAddr().String()}}
	for range 2 {
		if ip, err := r.Lookup(context.Background(), "api2.cursor.sh"); err != nil || ip != "192.0.2.7" {
			t.Fatalf("%s %v", ip, err)
		}
	}
	if n := queries.Load(); n != 1 {
		t.Errorf("%d queries, want a cached answer", n)
	}

	for host, want := range map[string]bool{"daily-cloudcode-pa.googleapis.com": true, "runtime.us-east-1.kiro.dev": true, "oauth2.googleapis.com": false} {
		if Bypass(host) != want {
			t.Errorf("Bypass(%s) != %v", host, want)
		}
	}
	old := Google
	Google = r
	defer func() { Google = old }()
	var dialed []string
	dial := Dial(func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return nil, nil
	})
	_, _ = dial(context.Background(), "tcp", "q.us-east-1.amazonaws.com:443")
	_, _ = dial(context.Background(), "tcp", "example.com:443")
	if len(dialed) != 2 || dialed[0] != "192.0.2.7:443" || dialed[1] != "example.com:443" {
		t.Errorf("dialed %v", dialed)
	}
}

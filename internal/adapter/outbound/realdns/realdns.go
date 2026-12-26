// Package realdns resolves the hosts the MITM proxy redirects in the hosts
// file through public DNS, so the gateway and the proxy itself reach the real
// servers instead of looping back to 127.0.0.1 (from 9router
// open-sse/utils/proxyFetch.js resolveRealIP and src/mitm/server.js
// resolveTargetIP).
package realdns

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// BypassHosts are matched as substrings of the host name, as in the original
// (so "cloudcode-pa" also covers its "daily-" variant). The original list
// lacks runtime.us-east-1.kiro.dev, although its MITM redirects that host.
var BypassHosts = []string{
	"cloudcode-pa.googleapis.com",
	"api.individual.githubcopilot.com",
	"q.us-east-1.amazonaws.com",
	"codewhisperer.us-east-1.amazonaws.com",
	"runtime.us-east-1.kiro.dev",
	"api2.cursor.sh",
}

const cacheTTL = 5 * time.Minute

// Resolver looks up A records over UDP without consulting the hosts file.
// net.Resolver cannot be used: it always reads the hosts file first.
type Resolver struct {
	Servers []string // host:port
	Timeout time.Duration

	mu    sync.Mutex
	cache map[string]entry
}

type entry struct {
	ip     string
	expiry time.Time
}

// Google is the resolver of the original's fetch wrapper.
var Google = &Resolver{Servers: []string{"8.8.8.8:53", "8.8.4.4:53"}}

// Lookup returns the first IPv4 address of host.
func (r *Resolver) Lookup(ctx context.Context, host string) (string, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	r.mu.Lock()
	e, ok := r.cache[host]
	r.mu.Unlock()
	if ok && time.Now().Before(e.expiry) {
		return e.ip, nil
	}
	var last error = errors.New("no DNS servers")
	for try := 0; try < 2; try++ {
		for _, s := range r.Servers {
			ip, err := r.query(ctx, s, host)
			if err == nil {
				r.mu.Lock()
				if r.cache == nil {
					r.cache = map[string]entry{}
				}
				r.cache[host] = entry{ip, time.Now().Add(cacheTTL)}
				r.mu.Unlock()
				return ip, nil
			}
			if last = err; ctx.Err() != nil {
				return "", err
			}
		}
	}
	return "", last
}

func (r *Resolver) query(ctx context.Context, server, host string) (string, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp", server)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	dl, _ := ctx.Deadline()
	_ = conn.SetDeadline(dl)

	msg := make([]byte, 12, 64)
	if _, err := rand.Read(msg[:2]); err != nil {
		return "", err
	}
	id := [2]byte{msg[0], msg[1]}
	msg[2], msg[5] = 1, 1 // recursion desired, one question
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return "", fmt.Errorf("invalid host name %q", host)
		}
		msg = append(append(msg, byte(len(label))), label...)
	}
	msg = append(msg, 0, 0, 1, 0, 1) // root, type A, class IN
	if _, err := conn.Write(msg); err != nil {
		return "", err
	}
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return "", err
		}
		if n >= len(msg) && buf[0] == id[0] && buf[1] == id[1] && buf[2]&0x80 != 0 {
			return firstA(buf[:n], len(msg), host)
		}
	}
}

// firstA returns the first A record after the echoed question.
func firstA(b []byte, off int, host string) (string, error) {
	if rcode := b[3] & 0x0f; rcode != 0 {
		return "", fmt.Errorf("lookup %s: DNS error code %d", host, rcode)
	}
	for i := binary.BigEndian.Uint16(b[6:]); i > 0; i-- {
		for { // skip the owner name
			if off >= len(b) {
				return "", errors.New("short DNS answer")
			}
			l := int(b[off])
			if l&0xc0 == 0xc0 {
				off += 2
				break
			}
			off += 1 + l
			if l == 0 {
				break
			}
		}
		if off+10 > len(b) {
			return "", errors.New("short DNS answer")
		}
		typ, size := binary.BigEndian.Uint16(b[off:]), int(binary.BigEndian.Uint16(b[off+8:]))
		off += 10
		if off+size > len(b) {
			return "", errors.New("short DNS answer")
		}
		if typ == 1 && size == 4 {
			return net.IP(b[off : off+4]).String(), nil
		}
		off += size
	}
	return "", fmt.Errorf("lookup %s: no A record", host)
}

// Bypass reports whether host may be redirected by the MITM hosts entries.
func Bypass(host string) bool {
	for _, h := range BypassHosts {
		if strings.Contains(host, h) {
			return true
		}
	}
	return false
}

// DialFunc is the DialContext signature of http.Transport.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Dial wraps base: MITM-redirected hosts are dialed at their public address
// (TLS still verifies the host name); when the lookup fails, base is used.
// Behind a proxy the transport dials the proxy, so nothing changes there.
func Dial(base DialFunc) DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(addr); err == nil && Bypass(strings.ToLower(host)) {
			if ip, err := Google.Lookup(ctx, host); err == nil {
				if c, err := base(ctx, network, net.JoinHostPort(ip, port)); err == nil {
					return c, nil
				}
			}
		}
		return base(ctx, network, addr)
	}
}

// Install applies Dial to http.DefaultTransport, as the original patches the
// global fetch. Call it once at startup.
func Install() {
	if t, ok := http.DefaultTransport.(*http.Transport); ok && t.DialContext != nil {
		t.DialContext = Dial(t.DialContext)
	}
}

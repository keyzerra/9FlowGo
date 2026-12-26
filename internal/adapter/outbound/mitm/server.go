package mitm

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/realdns"
)

// Port of 9router src/mitm/server.js (the elevated proxy process).

const (
	listenPort    = "443"
	healthPath    = "/_mitm_health"
	internalValue = "local" // x-request-source of the gateway's own requests
)

// hostRewrite sends chat requests to the daily endpoint: the production one
// answers 429 to the same body and token.
var hostRewrite = map[string]string{"cloudcode-pa.googleapis.com": "daily-cloudcode-pa.googleapis.com"}

type server struct {
	dir       Dir
	root      *tls.Certificate
	router    *router
	dumps     *dumps
	transport http.RoundTripper // to the real upstream

	mu    sync.Mutex
	certs map[string]*tls.Certificate
}

// getCertificate issues certificates by SNI; without SNI the CA itself is
// served (health check by IP address).
func (s *server) getCertificate(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
	name := strings.ToLower(hi.ServerName)
	if name == "" {
		return s.root, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.certs[name]; c != nil {
		return c, nil
	}
	c, err := leafCert(name, s.root)
	if err != nil {
		errf("SNI error for %s: %v", name, err)
		return nil, err
	}
	s.certs[name] = c
	return c, nil
}

func (s *server) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w := &writer{ResponseWriter: rw}
	if r.RequestURI == healthPath {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(stringify(obj("ok", true, "pid", os.Getpid())))
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		errf("Unhandled error: %v", err)
		w.fail(http.StatusInternalServerError, mitmError(err.Error()))
		return
	}
	s.dumps.request(r, body)

	tool := toolForHost(r.Host)
	switch {
	case r.Header.Get("X-Request-Source") == internalValue, // the gateway itself: never loop
		tool == "", !isChatRequest(tool, r.RequestURI, r.Header.Get("X-Amz-Target")):
		s.passthrough(w, r, body)
		return
	case tool == "cursor": // binary protobuf, the model is not readable here
		interceptCursor(w)
		return
	}
	model := extractModel(r.RequestURI, body)
	mapped := ""
	if !neverMapped(tool, model) {
		mapped = mapModel(tool, model, s.dir.readAliases(tool))
	}
	switch {
	case mapped == "":
		s.passthrough(w, r, body)
	case tool == "antigravity":
		s.interceptAntigravity(w, r, body, mapped)
	case tool == "copilot":
		s.interceptCopilot(w, r, body, mapped)
	case tool == "kiro":
		s.interceptKiro(w, r, body, mapped)
	}
}

// passthrough forwards the request to the real host, found through public DNS
// because the hosts file points back here.
func (s *server) passthrough(w *writer, r *http.Request, body []byte) {
	host := hostOnly(r.Host)
	if host == "" {
		host = defaultTargetHost
	}
	target := host
	if h := hostRewrite[host]; h != "" && isGeneration(r.RequestURI) { // the daily host rejects auth requests
		target = h
	}
	d := s.dumps.response(r, "passthrough")
	headers := r.Header.Clone()
	if toolForHost(r.Host) == "antigravity" {
		body = overrideIDEVersion(body, headers, r.RequestURI)
	}
	bad := func(err error) {
		errf("Passthrough error: %v", err)
		d.write([]byte("\n[ERROR] " + err.Error() + "\n"))
		d.end()
		if !w.started {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "Bad Gateway")
		}
	}
	u, err := url.Parse("https://" + target + r.RequestURI)
	if err != nil {
		bad(err)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), strings.NewReader(string(body)))
	if err != nil {
		bad(err)
		return
	}
	for _, k := range []string{"Connection", "Keep-Alive", "Proxy-Connection", "Transfer-Encoding", "Upgrade", "Content-Length"} {
		headers.Del(k)
	}
	if _, ok := headers["User-Agent"]; !ok {
		headers["User-Agent"] = nil // do not add Go's default
	}
	req.Header = headers
	resp, err := s.transport.RoundTrip(req)
	if err != nil {
		bad(err)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		if k != "Connection" && k != "Keep-Alive" && k != "Transfer-Encoding" {
			w.Header()[k] = vs
		}
	}
	w.WriteHeader(resp.StatusCode)
	w.flush()
	d.head(resp.StatusCode, resp.Header)
	if err := copyBody(w, resp.Body, d); err != nil {
		bad(err)
		return
	}
	d.end()
}

// upstreamTransport negotiates HTTP/2 or HTTP/1.1 and dials the address from
// public DNS. Unlike the original it verifies the upstream certificate: these
// requests carry the user's IDE tokens.
func upstreamTransport() *http.Transport {
	dns := &realdns.Resolver{Servers: []string{"8.8.8.8:53"}}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ip := host
			if net.ParseIP(host) == nil {
				if ip, err = dns.Lookup(ctx, host); err != nil {
					return nil, err
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
		},
		TLSHandshakeTimeout: 15 * time.Second,
		ForceAttemptHTTP2:   true,
		DisableCompression:  true, // relay the body as sent
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
}

func newServer(dir Dir, routerBase, apiKey string) (*server, error) {
	if err := dir.ensure(); err != nil {
		return nil, err
	}
	if !exists(dir.rootKey()) || !exists(dir.rootCert()) {
		logf("Root CA missing, generating...")
		if err := dir.generateRootCA(); err != nil {
			return nil, err
		}
	}
	root, err := dir.loadRootCA()
	if err != nil {
		return nil, err
	}
	return &server{dir: dir, root: root, router: newRouter(routerBase, apiKey), dumps: newDumps(dir.dumpDir()),
		transport: upstreamTransport(), certs: map[string]*tls.Certificate{}}, nil
}

func (s *server) httpServer() *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0), // clients that do not trust the CA
		TLSConfig:         &tls.Config{GetCertificate: s.getCertificate, NextProtos: []string{"http/1.1"}},
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){}, // HTTP/1.1 only
	}
}

// RunServer runs the proxy until SIGTERM or SIGINT and returns the exit code.
// It reads ROUTER_API_KEY, MITM_ROUTER_BASE and MITM_LISTEN_HOST (default
// 127.0.0.1, the address the hosts file entries point to; the original listens
// on every interface).
func RunServer(dataDir string) int {
	ignoreBrokenPipe() // keep serving when the gateway that started us exits
	s, err := newServer(Dir(dataDir), os.Getenv("MITM_ROUTER_BASE"), os.Getenv("ROUTER_API_KEY"))
	if err != nil {
		errf("%v", err)
		return 1
	}
	host := os.Getenv("MITM_LISTEN_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, listenPort))
	if err != nil {
		switch {
		case errors.Is(err, syscall.EADDRINUSE):
			err = fmt.Errorf("Port %s already in use", listenPort)
		case errors.Is(err, os.ErrPermission):
			err = fmt.Errorf("Permission denied for port %s", listenPort)
		}
		errf("%v", err)
		return 1
	}
	srv := s.httpServer()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(ln, "", "") }()
	logf("🚀 Server ready on :%s", listenPort)
	select {
	case err := <-done:
		errf("%v", err)
		return 1
	case <-ctx.Done():
	}
	// Restore the hosts file so other apps keep working after exit.
	newSystem().removeAllDNSNow()
	sctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_ = srv.Shutdown(sctx)
	return 0
}

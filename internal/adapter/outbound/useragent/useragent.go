// Package useragent names 9FlowGo in outgoing requests. Go's own default
// ("Go-http-client/2.0") is refused by some providers' firewalls (Nous answers
// 403 to it before looking at the key).
package useragent

import "net/http"

// Name is sent when a request carries no User-Agent of its own.
const Name = "9flow-go/1.0"

// Transport sets Name on requests without a User-Agent. A header set to "" on
// purpose is left alone.
type Transport struct{ Base http.RoundTripper }

// Wrap returns rt with the default name; nil stands for http.DefaultTransport.
func Wrap(rt http.RoundTripper) http.RoundTripper { return Transport{Base: rt} }

func (t Transport) base() http.RoundTripper {
	if t.Base == nil {
		return http.DefaultTransport
	}
	return t.Base
}

func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if _, ok := r.Header["User-Agent"]; !ok {
		r = r.Clone(r.Context())
		r.Header.Set("User-Agent", Name)
	}
	return t.base().RoundTrip(r)
}

// CloseIdleConnections lets http.Client.CloseIdleConnections reach the base.
func (t Transport) CloseIdleConnections() {
	if c, ok := t.base().(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

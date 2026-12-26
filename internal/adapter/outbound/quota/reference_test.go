package quota

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// refCase is one recording of 9router's own quota code (testdata/gen_quota.mjs).
type refCase struct {
	Name string `json:"name"`
	Conn struct {
		Provider    string         `json:"provider"`
		APIKey      string         `json:"apiKey"`
		AccessToken string         `json:"accessToken"`
		PSD         map[string]any `json:"providerSpecificData"`
	} `json:"conn"`
	Answers []struct {
		Part    string            `json:"part"`
		Status  int               `json:"status"`
		Body    string            `json:"body"`
		Headers map[string]string `json:"headers"`
	} `json:"answers"`
	Requests []refRequest   `json:"requests"`
	Result   map[string]any `json:"result"`
	Error    string         `json:"error"`
}

type refRequest struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// Headers that differ on purpose or change with every request.
var freeHeaders = []string{"user-agent", "content-length", "x-cursor-checksum", "x-request-id", "x-client-key", "x-session-id", "x-cursor-config-version",
	"x-amzn-trace-id", "amz-sdk-invocation-id", "x-platform", "x-platform-version", "traceparent", "x-amz-user-agent", "x-cursor-client-version", "x-cursor-client-os",
	"x-cursor-client-arch", "x-cursor-timezone", "x-project-slug", "x-msh-device-name", "x-msh-device-model"}

func normalRequest(r refRequest) refRequest {
	h := map[string]string{}
	for k, v := range r.Headers {
		if k = strings.ToLower(k); !slices.Contains(freeHeaders, k) {
			h[k] = v
		}
	}
	r.Headers = h
	if u, err := url.Parse(r.URL); err == nil && h["yy"] == "" { // yy signs the URL: its order counts
		u.RawQuery = u.Query().Encode()
		r.URL = u.String()
	}
	b, _ := base64.StdEncoding.DecodeString(r.Body)
	var v any
	if json.Unmarshal(b, &v) == nil {
		b, _ = json.Marshal(v)
	}
	r.Body = string(b)
	return r
}

// normal makes two results comparable: absent and null are the same to the
// dashboard, and times only have to name the same instant.
func normal(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			if x = normal(x); x != nil {
				out[k] = x
			}
		}
		return out
	case []any:
		for i := range v {
			v[i] = normal(v[i])
		}
	case float64:
		return math.Round(v*1e6) / 1e6
	case string:
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UTC().Format(time.RFC3339Nano)
		}
	}
	return v
}

func asJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Every provider asks for the same data as 9router and reads it the same way.
func TestQuotaMatches9router(t *testing.T) {
	raw, err := os.ReadFile("testdata/quota.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []refCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			var seen []refRequest
			mu := make(chan struct{}, 1)
			client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				mu <- struct{}{}
				defer func() { <-mu }()
				req := refRequest{Method: r.Method, URL: r.URL.String(), Headers: map[string]string{}}
				for k := range r.Header {
					req.Headers[k] = r.Header.Get(k)
				}
				if r.Body != nil {
					b, _ := io.ReadAll(r.Body)
					req.Body = base64.StdEncoding.EncodeToString(b)
				}
				seen = append(seen, req)
				resp := &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}
				for _, a := range c.Answers {
					if strings.Contains(r.URL.String(), a.Part) {
						resp.StatusCode, resp.Body = a.Status, io.NopCloser(bytes.NewReader([]byte(a.Body)))
						for k, v := range a.Headers {
							resp.Header.Set(k, v)
						}
						break
					}
				}
				return resp, nil
			})}
			psd, _ := json.Marshal(c.Conn.PSD)
			opts := map[string]string{"oauth_psd": string(psd)}
			for k, v := range c.Conn.PSD {
				if s, ok := v.(string); ok {
					opts[k] = s
				}
			}
			now, _ := time.Parse(time.RFC3339, "2026-11-20T08:30:00Z")
			f := &Fetcher{Client: client, Now: func() time.Time { return now }}
			out, err := f.Fetch(context.Background(), port.QuotaRequest{Provider: c.Conn.Provider, APIKey: c.Conn.APIKey,
				AccessToken: c.Conn.AccessToken, Options: opts, Force: true})
			if c.Error != "" {
				if err == nil || err.Error() != c.Error {
					t.Errorf("error\n want %s\n got  %v %s", c.Error, err, asJSON(out))
				}
			} else {
				var got map[string]any
				_ = json.Unmarshal([]byte(asJSON(out)), &got)
				if a, b := normal(c.Result), normal(got); err != nil || !reflect.DeepEqual(a, b) {
					t.Errorf("result %v\n want %s\n got  %s", err, asJSON(a), asJSON(b))
				}
			}
			key := func(rs []refRequest) []string {
				var out []string
				for _, r := range rs {
					out = append(out, asJSON(normalRequest(r)))
				}
				slices.Sort(out) // some are sent at the same time
				return out
			}
			// The reference was recorded on Linux; Google is told the real platform.
			for i := range c.Requests {
				b, _ := base64.StdEncoding.DecodeString(c.Requests[i].Body)
				b = bytes.Replace(b, []byte(`"platform":3`), fmt.Appendf(nil, `"platform":%d`, platformEnum()), 1)
				c.Requests[i].Body = base64.StdEncoding.EncodeToString(b)
			}
			if a, b := key(c.Requests), key(seen); !slices.Equal(a, b) {
				t.Errorf("requests\n want %s\n got  %s", strings.Join(a, "\n      "), strings.Join(b, "\n      "))
			}
		})
	}
}

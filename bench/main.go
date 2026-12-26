// bench is the fake provider and the load generator of run.py.
//
//	bench upstream ADDR
//	bench proxy ADDR TARGET      (for page timings; keeps pages from calling other sites)
//	bench load -url U -key K -body FILE -n 2000 -c 32 [-stream] [-get] [-cookie C] [-want TEXT]
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const chunks = 40
const chunkEvery = 5 * time.Millisecond

// An OpenAI-compatible provider that answers at once, or streams 40 pieces 5 ms apart.
func upstream(addr string) {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"object":"list","data":[{"id":"m1","object":"model"}]}`)
			return
		}
		var in struct {
			Stream bool `json:"stream"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		io.Copy(io.Discard, r.Body)
		const usage = `{"prompt_tokens":100,"completion_tokens":40,"total_tokens":140}`
		if !in.Stream {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"Hello from the bench"},"finish_reason":"stop"}],"usage":`+usage+`}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		event := func(delta, finish, use string) {
			fmt.Fprintf(w, `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m1","choices":[{"index":0,"delta":%s,"finish_reason":%s}]%s}`+"\n\n", delta, finish, use)
			f.Flush()
		}
		event(`{"role":"assistant","content":""}`, "null", "")
		tick := time.NewTicker(chunkEvery)
		defer tick.Stop()
		for i := range chunks {
			if i > 0 {
				<-tick.C
			}
			event(fmt.Sprintf(`{"content":"piece%d "}`, i), "null", "")
		}
		event(`{}`, `"stop"`, `,"usage":`+usage)
		io.WriteString(w, "data: [DONE]\n\n")
	})
	fmt.Fprintln(os.Stderr, http.ListenAndServe(addr, nil))
	os.Exit(1)
}

func proxy(addr, target string) {
	u, _ := url.Parse(target)
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u); r.Out.Host = u.Host }, FlushInterval: -1}
	p.ModifyResponse = func(r *http.Response) error {
		if r.Header.Get("Content-Security-Policy") == "" {
			r.Header.Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob:")
		}
		return nil
	}
	fmt.Fprintln(os.Stderr, http.ListenAndServe(addr, p))
	os.Exit(1)
}

func pick(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	return v[min(len(v)-1, int(p*float64(len(v))))]
}

func load(args []string) {
	fs := flag.NewFlagSet("load", flag.ExitOnError)
	address, key := fs.String("url", "", ""), fs.String("key", "", "")
	file, cookie := fs.String("body", "", ""), fs.String("cookie", "", "")
	want := fs.String("want", "", "text a good answer holds")
	first := fs.String("first", "piece0", "text that marks the first streamed piece")
	n, c := fs.Int("n", 1000, ""), fs.Int("c", 1, "")
	stream, get := fs.Bool("stream", false, ""), fs.Bool("get", false, "")
	fs.Parse(args)
	var body []byte
	if *file != "" {
		body, _ = os.ReadFile(*file)
	}
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: *c, MaxConnsPerHost: *c, DisableCompression: true}, Timeout: 60 * time.Second}
	var next, bad, size atomic.Int64
	var mu sync.Mutex
	var total, ttft []float64
	var sample atomic.Value
	var wg sync.WaitGroup
	start := time.Now()
	for range *c {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var t, f []float64
			for next.Add(1) <= int64(*n) {
				method := http.MethodPost
				if *get {
					method = http.MethodGet
				}
				req, _ := http.NewRequest(method, *address, bytes.NewReader(body))
				if !*get {
					req.Header.Set("Content-Type", "application/json")
				}
				if *key != "" {
					req.Header.Set("Authorization", "Bearer "+*key)
				}
				if *cookie != "" {
					req.Header.Set("Cookie", *cookie)
				}
				t0 := time.Now()
				res, err := client.Do(req)
				if err != nil {
					bad.Add(1)
					sample.CompareAndSwap(nil, err.Error())
					continue
				}
				var text []byte
				if *stream {
					rd := bufio.NewReader(res.Body)
					seen := false
					for {
						line, err := rd.ReadBytes('\n')
						text = append(text, line...)
						if !seen && bytes.Contains(line, []byte(*first)) {
							seen = true
							f = append(f, float64(time.Since(t0).Microseconds())/1000)
						}
						if err != nil {
							break
						}
					}
				} else {
					text, _ = io.ReadAll(res.Body)
				}
				res.Body.Close()
				size.Store(int64(len(text)))
				if res.StatusCode != 200 || !strings.Contains(string(text), *want) {
					bad.Add(1)
					sample.CompareAndSwap(nil, fmt.Sprintf("%d %.300s", res.StatusCode, text))
					continue
				}
				t = append(t, float64(time.Since(t0).Microseconds())/1000)
			}
			mu.Lock()
			total, ttft = append(total, t...), append(ttft, f...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	secs := time.Since(start).Seconds()
	sort.Float64s(total)
	sort.Float64s(ttft)
	out := map[string]any{"ok": len(total), "bad": bad.Load(), "rps": float64(len(total)) / secs, "p50": pick(total, .5), "p95": pick(total, .95),
		"p99": pick(total, .99), "bytes": size.Load()}
	if *stream {
		out["ttft50"], out["ttft95"] = pick(ttft, .5), pick(ttft, .95)
	}
	if s, _ := sample.Load().(string); s != "" {
		out["error"] = s
	}
	json.NewEncoder(os.Stdout).Encode(out)
}

func main() {
	switch {
	case len(os.Args) > 2 && os.Args[1] == "upstream":
		upstream(os.Args[2])
	case len(os.Args) > 3 && os.Args[1] == "proxy":
		proxy(os.Args[2], os.Args[3])
	case len(os.Args) > 2 && os.Args[1] == "load":
		load(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "usage: bench upstream ADDR | bench load ...")
		os.Exit(2)
	}
}

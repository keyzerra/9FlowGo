package pxrender

// Monitor backs the pxpipe dashboard routes (from 9router src/lib/pxpipe/
// {service,events}.js and src/app/api/pxpipe/*). The renderer is native Go,
// so there is nothing to download: "install" only runs the health check,
// and start/stop pause or resume pxpipe without a restart.

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
)

// Monitor records pxpipe events in DIR/events.jsonl (rotated at 5 MiB).
type Monitor struct {
	Dir string

	mu       sync.Mutex
	paused   bool
	loadedAt time.Time
}

// NewMonitor returns a running monitor.
func NewMonitor(dir string) *Monitor { return &Monitor{Dir: dir, loadedAt: time.Now()} }

var _ tokensaver.PxpipeRecorder = (*Monitor)(nil)

func (m *Monitor) file() string    { return filepath.Join(m.Dir, "events.jsonl") }
func (m *Monitor) rotated() string { return m.file() + ".1" }

// Paused implements tokensaver.PxpipeRecorder.
func (m *Monitor) Paused() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.paused
}

type event struct {
	TS int64 `json:"ts"`
	tokensaver.PxpipeEvent
}

// Record implements tokensaver.PxpipeRecorder.
func (m *Monitor) Record(ev tokensaver.PxpipeEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if os.MkdirAll(m.Dir, 0o700) != nil {
		return
	}
	if fi, err := os.Stat(m.file()); err == nil && fi.Size() > 5<<20 {
		_ = os.Rename(m.file(), m.rotated())
	}
	f, err := os.OpenFile(m.file(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(event{TS: time.Now().UnixMilli(), PxpipeEvent: ev})
	_, _ = f.Write(append(b, '\n'))
}

// Status is GET /api/pxpipe/status (without the settings part).
func (m *Monitor) Status() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	running := !m.paused
	var loaded any
	up := int64(0)
	if running {
		loaded = m.loadedAt.UnixMilli()
		up = time.Since(m.loadedAt).Milliseconds()
	}
	return map[string]any{"installed": true, "installing": false, "version": "native", "path": nil, "running": running,
		"loadedAt": loaded, "uptimeMs": up, "npmAvailable": false, "mode": "native"}
}

// Start resumes pxpipe.
func (m *Monitor) Start() map[string]any {
	m.mu.Lock()
	if m.paused {
		m.paused, m.loadedAt = false, time.Now()
	}
	m.mu.Unlock()
	return m.Status()
}

// Stop pauses pxpipe; it reports whether it was running.
func (m *Monitor) Stop() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	was := !m.paused
	m.paused = true
	return was
}

// Health renders a sample request with the native renderer.
func (m *Monitor) Health() map[string]any {
	checks := []map[string]any{{"id": "installed", "label": "PXPIPE renderer (native)", "ok": true, "detail": "built in"}}
	start := time.Now()
	sample := strings.Repeat("func main() { fmt.Println(\"9flow-go pxpipe self test\") }\n", 400)
	body := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": sample}}},
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}}},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "summarize"}}}}}
	info := tokensaver.ApplyPxpipe(body, Renderer{})
	ok := info.ImageCount > 0
	detail := time.Since(start).Round(time.Millisecond).String()
	checks = append(checks, map[string]any{"id": "transform", "label": "Test request transforms", "ok": ok, "detail": detail})
	var errMsg any
	if !ok {
		errMsg = "Self-test failed: nothing was rendered"
	}
	return map[string]any{"healthy": ok, "checks": checks, "error": errMsg}
}

func (m *Monitor) read() []event {
	var out []event
	for _, f := range []string{m.rotated(), m.file()} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e event
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				out = append(out, e)
			}
		}
		fh.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

// Events returns the newest events first.
func (m *Monitor) Events(limit int) []event {
	evs := m.read()
	if limit > 0 && len(evs) > limit {
		evs = evs[len(evs)-limit:]
	}
	for i, j := 0, len(evs)-1; i < j; i, j = i+1, j-1 {
		evs[i], evs[j] = evs[j], evs[i]
	}
	if evs == nil {
		evs = []event{} // a list in JSON too
	}
	return evs
}

type totals struct {
	Requests          int     `json:"requests"`
	Compressed        int     `json:"compressed"`
	Bypassed          int     `json:"bypassed"`
	Errors            int     `json:"errors"`
	TokensBeforeEst   int     `json:"tokensBeforeEst"`
	TokensAfterEst    int     `json:"tokensAfterEst"`
	TokensSavedEst    int     `json:"tokensSavedEst"`
	SavedPct          float64 `json:"savedPct"`
	ImagesGenerated   int     `json:"imagesGenerated"`
	CompressionTimeMs int64   `json:"compressionTimeMs"`
	AvgCompressionMs  int64   `json:"avgCompressionMs"`
}

func (t *totals) add(e event) {
	t.Requests++
	switch {
	case e.Applied:
		t.Compressed++
		t.TokensBeforeEst += e.TokensBeforeEst
		t.TokensAfterEst += e.TokensAfterEst
		t.TokensSavedEst += e.TokensSavedEst
		t.ImagesGenerated += e.ImageCount
		t.CompressionTimeMs += e.DurationMs
	case e.Reason == "transform_error" || e.Reason == "timeout":
		t.Errors++
	default:
		t.Bypassed++
	}
}

func (t *totals) finish() {
	if t.TokensBeforeEst > 0 {
		t.SavedPct = math.Round(float64(t.TokensSavedEst)/float64(t.TokensBeforeEst)*10000) / 100
	}
	if t.Compressed > 0 {
		t.AvgCompressionMs = int64(math.Round(float64(t.CompressionTimeMs) / float64(t.Compressed)))
	}
}

// Stats aggregates events by window and day (30-day timeline).
func (m *Monitor) Stats(recent int) map[string]any {
	evs := m.read()
	now := time.Now()
	y, mo, d := now.Date()
	today := time.Date(y, mo, d, 0, 0, 0, 0, now.Location()).UnixMilli()
	const day = int64(24 * time.Hour / time.Millisecond)
	w := map[string]*totals{"all": {}, "today": {}, "yesterday": {}, "last7d": {}, "last30d": {}}
	type bucket struct {
		Date           string `json:"date"`
		TokensSavedEst int    `json:"tokensSavedEst"`
		Compressed     int    `json:"compressed"`
		Requests       int    `json:"requests"`
	}
	var timeline []*bucket
	idx := map[string]*bucket{}
	for i := 29; i >= 0; i-- {
		k := time.UnixMilli(today - int64(i)*day).UTC().Format("2006-01-02")
		b := &bucket{Date: k}
		timeline = append(timeline, b)
		idx[k] = b
	}
	nowMs := now.UnixMilli()
	for _, e := range evs {
		w["all"].add(e)
		if e.TS >= today {
			w["today"].add(e)
		} else if e.TS >= today-day {
			w["yesterday"].add(e)
		}
		if e.TS >= nowMs-7*day {
			w["last7d"].add(e)
		}
		if e.TS >= nowMs-30*day {
			w["last30d"].add(e)
		}
		if b := idx[time.UnixMilli(e.TS).UTC().Format("2006-01-02")]; b != nil {
			b.Requests++
			if e.Applied {
				b.Compressed++
				b.TokensSavedEst += e.TokensSavedEst
			}
		}
	}
	for _, t := range w {
		t.finish()
	}
	return map[string]any{"windows": w, "timeline": timeline, "recent": m.Events(recent)}
}

// EventsJSON is Events for the HTTP layer.
func (m *Monitor) EventsJSON(limit int) any { return m.Events(limit) }

package upstream

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Port of 9router open-sse/shared/qoder/queue.js. A model without capacity
// answers code 10605 / isQueued in the first SSE frame; the same request
// succeeds once the queue drains.

var qoderNumber = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)

type qoderQueue struct {
	code, subCode, modelKey, queueType string
	queued, available                  *bool
	retryAfter, waitTime               *float64
}

func qoderParse(s string) any {
	if s = strings.TrimSpace(s); s == "" || s[0] != '{' && s[0] != '[' {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}
	return v
}

// read takes the first value seen for each field.
func (q *qoderQueue) read(m map[string]any) {
	text := func(dst *string, v any) {
		if s, ok := v.(string); ok && *dst == "" {
			*dst = strings.TrimSpace(s)
		}
	}
	flag := func(dst **bool, v any) {
		if *dst == nil && (v == true || v == false || v == "true" || v == "false") {
			b := v == true || v == "true"
			*dst = &b
		}
	}
	number := func(dst **float64, v any) {
		if *dst != nil {
			return
		}
		if s, ok := v.(string); ok && qoderNumber.MatchString(strings.TrimSpace(s)) {
			v, _ = strconv.ParseFloat(strings.TrimSpace(s), 64)
		}
		if n, ok := v.(float64); ok {
			*dst = &n
		}
	}
	text(&q.code, m["code"])
	text(&q.subCode, m["subCode"])
	text(&q.modelKey, m["modelKey"])
	text(&q.queueType, m["queueType"])
	flag(&q.queued, m["isQueued"])
	flag(&q.available, m["serviceAvailable"])
	number(&q.retryAfter, m["retryAfterSeconds"])
	number(&q.waitTime, m["waitTime"])
}

// parseQoderQueue reads the queue signal of an error body, walking nested
// objects and JSON-encoded strings; nil when there is none.
func parseQoderQueue(body string) *qoderQueue {
	q := &qoderQueue{}
	seen := map[string]bool{}
	for todo := []any{qoderParse(body)}; len(todo) > 0; todo = todo[1:] {
		switch node := todo[0].(type) {
		case map[string]any:
			q.read(node)
			for _, k := range []string{"error", "data", "body", "message", "cause", "result", "payload"} {
				if s, ok := node[k].(string); !ok {
					todo = append(todo, node[k])
				} else if !seen[s] {
					seen[s] = true
					todo = append(todo, qoderParse(s))
				}
			}
		case []any:
			todo = append(todo, node...)
		}
	}
	if q.queued != nil && *q.queued || q.available != nil && !*q.available || q.subCode == "RESOURCE_LIMIT" || q.code == "10605" {
		return q
	}
	return nil
}

// parseQoderQueueStatus reads the status endpoint; nil when unusable.
func parseQoderQueueStatus(body string) *qoderQueue {
	m := asMapAny(qoderParse(body))
	q := &qoderQueue{}
	q.read(m)
	if q.queued == nil {
		return nil
	}
	return q
}

// delay is the wait before the next attempt. The status endpoint has been
// seen hinting 2s while inference is still refused, so its hint never goes
// below the default interval.
func (q *qoderQueue) delay(fromStatus bool) time.Duration {
	d, hint := 30*time.Second, q.retryAfter
	if hint == nil {
		hint = q.waitTime
	}
	if hint != nil {
		d = time.Duration(*hint * float64(time.Second))
	}
	if fromStatus {
		d = max(d, 30*time.Second)
	}
	return min(time.Minute, max(15*time.Second, d))
}

func qoderQueueURL(base, requestSet, model, queueType string) string {
	q := url.Values{}
	for k, v := range map[string]string{"requestSetId": requestSet, "modelKey": model, "queueType": queueType} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return base + "/algo/api/v2/service/ask/queue/status?" + q.Encode()
}

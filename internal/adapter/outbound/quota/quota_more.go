package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Port of 9router open-sse/services/usage/opencode-go.js, opencode-zen.js
// and opendesign.js.

func (f *Fetcher) opencodeGo(ctx context.Context, _, key string) result {
	return f.opencode(ctx, "OpenCode Go", "opencode-go", key, "subscription")
}

func (f *Fetcher) opencodeZen(ctx context.Context, _, key string) result {
	return f.opencode(ctx, "OpenCode Zen", "opencode-zen", key, "billing")
}

func (f *Fetcher) opencode(ctx context.Context, plan, urlKey, key, entitlement string) result {
	r, err := f.call(ctx, http.MethodGet, f.url(urlKey), key, nil)
	if err != nil {
		return netErr(plan, err)
	}
	switch {
	case r.status == 401:
		return result{"plan": plan, "message": plan + " authentication failed. Check the API key."}
	case r.status == 403:
		if str(obj(r.json["error"])["type"]) == "EntitlementError" {
			return result{"plan": plan, "message": plan + " " + entitlement + " required for this API key."}
		}
		return result{"plan": plan, "message": plan + " access forbidden for this API key."}
	case r.status < 200 || r.status >= 300:
		return result{"plan": plan, "message": fmt.Sprintf("%s usage API error (%d).", plan, r.status)}
	}
	u := obj(r.json["usage"])
	if u == nil {
		return result{"plan": plan, "message": plan + " usage response did not contain quota data."}
	}
	q := quotas{}
	for _, p := range [][2]string{{"rolling", "Rolling"}, {"weekly", "Weekly"}, {"monthly", "Monthly"}} {
		b := obj(u[p[0]])
		if b == nil {
			continue
		}
		pct, ok := num(b["percent"])
		if !ok {
			continue
		}
		used := clamp(pct, 0, 100)
		q[p[1]] = map[string]any{"used": used, "total": 100, "remaining": 100 - used, "remainingPercentage": 100 - used,
			"resetAt": resetTime(b["resetsAt"]), "unlimited": false}
	}
	if len(q) == 0 {
		return result{"plan": plan, "message": plan + " usage response did not contain valid quota data."}
	}
	return result{"plan": plan, "quotas": q}
}

func str(v any) string { s, _ := v.(string); return s }

const (
	odPlan           = "OpenDesign Go"
	odMissingControl = "OpenDesign Go: control key not configured. Add the Control Key (vela_ctrl_...) from the quota card, or reconnect the provider with OpenDesign Sign-in; the runtime key sk-amr cannot read quota."
)

type odReply struct {
	ok   bool
	body map[string]any
	err  string
}

func (f *Fetcher) odGet(ctx context.Context, u, key, workspace string) odReply {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return odReply{err: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if workspace != "" {
		req.Header.Set("x-vela-workspace-id", workspace)
	}
	c := f.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return odReply{err: lastErr(err)}
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if t := string(b); t != "" {
			if len(t) > 120 {
				t = t[:120]
			}
			e += ": " + t
		}
		return odReply{err: e}
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		return odReply{err: "response was not JSON"}
	}
	return odReply{ok: true, body: m}
}

func lastErr(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i > 0 && strings.Contains(msg, "http") {
		return msg[i+2:]
	}
	return msg
}

var odDigits = regexp.MustCompile(`^\d+$`)

func odCredits(v any) *big.Int {
	switch t := v.(type) {
	case float64:
		if t >= 0 && t == math.Trunc(t) && t <= 1<<53-1 {
			return big.NewInt(int64(t))
		}
	case string:
		t = strings.TrimSpace(t)
		if odDigits.MatchString(t) {
			n, ok := new(big.Int).SetString(t, 10)
			if ok {
				return n
			}
		}
	}
	return nil
}

func odWindow(w map[string]any) map[string]any {
	used, limit := odCredits(w["usedCredits"]), odCredits(w["limitCredits"])
	if used == nil || limit == nil || limit.Sign() <= 0 {
		return nil
	}
	uc := used
	if uc.Cmp(limit) > 0 {
		uc = limit
	}
	rem := new(big.Int).Sub(limit, uc)
	ratio := new(big.Int).Div(new(big.Int).Mul(rem, big.NewInt(1000000000)), limit)
	rf, _ := new(big.Float).SetInt(ratio).Float64()
	pct := clamp(rf/10000000, 0, 100)
	uf, _ := new(big.Float).SetInt(used).Float64()
	lf, _ := new(big.Float).SetInt(limit).Float64()
	return map[string]any{"used": uf, "total": lf, "remainingPercentage": math.Round(pct*100) / 100,
		"resetAt": resetTime(w["resetsAt"]), "unlimited": false}
}

func (f *Fetcher) opendesign(ctx context.Context, opts map[string]string) result {
	key := strings.TrimSpace(opts["opendesignControlKey"])
	if key == "" {
		return result{"plan": odPlan, "message": odMissingControl}
	}
	base := f.url("opendesign")
	ws := strings.TrimSpace(opts["opendesignWorkspaceId"])
	if ws == "" {
		r := f.odGet(ctx, base+"/workspaces", key, "")
		var reason string
		if !r.ok {
			reason = r.err
		} else {
			var ids []string
			for _, it := range arr(r.body["items"]) {
				if id := strings.TrimSpace(str(obj(it)["workspaceId"])); id != "" {
					ids = append(ids, id)
				}
			}
			switch {
			case len(ids) == 0:
				reason = "no workspace found for this Control Key"
			case len(ids) > 1:
				reason = fmt.Sprintf("This Control Key sees %d workspaces (%s). Pick the account's workspace in the provider settings (providerSpecificData.opendesignWorkspaceId) so another workspace's quota is not shown here.", len(ids), strings.Join(ids, ", "))
			default:
				ws = ids[0]
			}
		}
		if ws == "" {
			return result{"plan": odPlan, "message": "Unable to resolve the OpenDesign workspace: " + reason + ". Check the Control Key (vela_ctrl_...) or set workspaceId manually."}
		}
	}
	esc := url.PathEscape(ws)
	var pre, bal odReply
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); pre = f.odGet(ctx, base+"/workspaces/"+esc+"/billing/preflight", key, ws) }()
	go func() { defer wg.Done(); bal = f.odGet(ctx, base+"/workspaces/"+esc+"/wallet/balance", key, ws) }()
	wg.Wait()
	matches := func(b map[string]any) bool {
		s, ok := b["workspaceId"].(string)
		return ok && strings.TrimSpace(s) == ws
	}
	q := quotas{}
	var errs []string
	switch {
	case !pre.ok:
		errs = append(errs, "preflight: "+pre.err)
	case !matches(pre.body):
		errs = append(errs, "preflight: workspaceId mismatch")
	default:
		cp := obj(pre.body["codingPlan"])
		wins := arr(cp["windows"])
		if eligible, isBool := cp["eligible"].(bool); !(isBool && !eligible) && len(wins) > 0 {
			for _, nw := range []struct {
				secs float64
				name string
			}{{18000, "Session (5h)"}, {604800, "Weekly (7d)"}} {
				for _, w := range wins {
					if m := obj(w); m != nil && numOr(m["durationSeconds"], -1) == nw.secs {
						if v := odWindow(m); v != nil {
							q[nw.name] = v
						}
						break
					}
				}
			}
		}
	}
	switch {
	case !bal.ok:
		errs = append(errs, "wallet: "+bal.err)
	case !matches(bal.body):
		errs = append(errs, "wallet: workspaceId mismatch")
	default:
		if raw, ok := bal.body["balanceUsd"].(string); ok && strings.TrimSpace(raw) != "" {
			if d, ok := num(raw); ok && d >= 0 {
				q["Balance ($)"] = map[string]any{"used": 0, "total": math.Round(d*100) / 100, "remainingPercentage": 100,
					"resetAt": nil, "unlimited": false, "unit": "USD"}
			}
		}
	}
	if len(q) == 0 && len(errs) >= 2 {
		return result{"plan": odPlan, "message": "Could not read OpenDesign Go quota — " + strings.Join(errs, "; ")}
	}
	if len(q) == 0 {
		tail := ""
		if len(errs) > 0 {
			tail = " (" + strings.Join(errs, "; ") + ")"
		}
		return result{"plan": odPlan, "message": "OpenDesign Go is connected but this account reports no quota" + tail + ".", "quotas": quotas{}}
	}
	return result{"plan": odPlan, "quotas": q}
}

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// routerTimeout bounds the smart-combo decision call.
const routerTimeout = 8 * time.Second

// defaultRouterModel decides for smart combos without a router model.
const defaultRouterModel = "oc/jev-1.13-free"

// maxTransientWait is the longest cooldown worth sitting out before a combo
// moves on from a briefly overloaded member.
const maxTransientWait = 5 * time.Second

// deferFunc queues attempts behind the capable members of the calling combo.
type deferFunc func([]comboAttempt)

// comboAttempt is one seat of a combo run.
type comboAttempt struct {
	model  string
	run    func(req *request, later deferFunc) (*ChatResult, error)
	failed func()
	// nested seats may queue their last resorts on the running combo.
	nested bool
	// lastResort cannot read the request's media: a nested combo hands it to
	// its parent, whose capable members go first.
	lastResort bool
}

// comboRun is one pass over a member list (9router handleComboChat).
type comboRun struct {
	name     string
	models   []string
	strategy routing.ComboStrategy
	sticky   int
	cfg      combo.Config
	need     map[string]bool
	rank     func(string) int // nil when the request needs no capability
	later    deferFunc
	run      func(req *request, model string, later deferFunc) (*ChatResult, error)
}

// runCombo serves a combo. path holds the combos already being expanded;
// members on it are skipped, which stops cycles (a → b → a).
func (s *ChatService) runCombo(ctx context.Context, req *request, cb *combo.Combo, path map[string]bool, later deferFunc) (*ChatResult, error) {
	if len(cb.Models) == 0 {
		return nil, newError(http.StatusBadRequest, "Invalid model format")
	}
	path = maps.Clone(path)
	if path == nil {
		path = map[string]bool{}
	}
	path[cb.Name] = true
	members := make([]string, 0, len(cb.Models))
	for _, m := range cb.Models {
		if m != "" && !path[m] {
			members = append(members, m)
		}
	}
	if len(members) == 0 {
		return nil, newError(http.StatusBadRequest, "No reachable combo members")
	}

	strategy := cb.Strategy
	if strategy == "" {
		strategy = req.settings.ComboStrategy
	}
	if strategy == "" {
		strategy = routing.ComboFallback
	}
	need := requiredCapabilities(req.cmd.Body)
	var rank func(string) int
	if hasHard(need) {
		rank = s.capabilityRank(ctx, need, path)
	}
	if strategy == routing.ComboFusion {
		return s.runFusion(ctx, req, cb, members, path, rank, later)
	}

	pool := s.capacityPool(ctx, req.settings, req.key, members, rank)
	models := append(slices.Clone(pool), members...)
	s.info("CHAT", "Combo %q with %d models (strategy: %s, sticky: %d)", cb.Name, len(models), strategy, req.settings.ComboStickyLimit)
	return s.tryCombo(ctx, req, comboRun{name: cb.Name, models: models, strategy: strategy,
		sticky: req.settings.ComboStickyLimit, cfg: cb.Config, need: need, rank: rank, later: later,
		run: func(req *request, model string, later deferFunc) (*ChatResult, error) {
			if slices.Contains(pool, model) {
				req = s.fitContext(ctx, req, model)
			}
			return s.runMember(ctx, req, model, path, later)
		}})
}

// tryCombo orders the members and tries them until one answers.
func (s *ChatService) tryCombo(ctx context.Context, req *request, r comboRun) (*ChatResult, error) {
	var order []string
	forget := func(string) {}
	switch r.strategy {
	case routing.ComboSmart:
		order, forget = s.smartOrder(ctx, req, r)
	case routing.ComboFastest:
		order, forget = s.fastestOrder(ctx, req, r)
	default:
		order = s.planner.Order(r.name, r.models, r.strategy, r.sticky)
	}
	capable := len(order)
	if r.rank != nil {
		sorted := slices.Clone(order)
		slices.SortStableFunc(sorted, func(a, b string) int { return r.rank(a) - r.rank(b) })
		if sorted[0] != order[0] {
			s.info("COMBO", "auto-switch for [%s] → %s", capList(r.need), sorted[0])
		}
		order = sorted
		if i := slices.IndexFunc(order, func(m string) bool { return r.rank(m) == tierUnsupported }); i >= 0 {
			capable = i
		}
	}

	attempts := make([]comboAttempt, len(order))
	for i, m := range order {
		attempts[i] = comboAttempt{model: m, failed: func() { forget(m) },
			run: func(req *request, later deferFunc) (*ChatResult, error) { return r.run(req, m, later) }}
		if r.rank != nil && (r.later != nil || capable > 1) {
			attempts[i].nested = i < capable && s.isCombo(ctx, m)
			attempts[i].lastResort = r.later != nil && i >= capable
		}
	}
	// What nested combos hand back follows every capable member but comes
	// before this combo's own last resorts.
	queue := func(more []comboAttempt) {
		attempts = slices.Insert(attempts, capable, more...)
		capable += len(more)
	}

	var fails comboFailures
	for i := 0; i < len(attempts); i++ {
		at := attempts[i]
		if r.later != nil && at.lastResort {
			r.later(slices.Clone(attempts[i:]))
			break
		}
		s.info("COMBO", "Trying model %d/%d: %s", i+1, len(attempts), at.model)
		var later deferFunc
		if at.nested {
			later = queue
		}
		res, err := at.run(req, later)
		if ctx.Err() != nil {
			if err == nil && res.Stream != nil {
				res.Stream.Close()
			}
			return nil, ctx.Err()
		}
		if err == nil {
			empty := s.emptyAnswer(res, at.model, i == len(attempts)-1)
			if empty == "" {
				return res, nil
			}
			at.failed()
			fails.add(&Error{Status: http.StatusBadGateway, Message: empty, Upstream: true}, false)
			continue
		}
		at.failed()
		if err := s.memberFailed(ctx, &fails, at.model, err); err != nil {
			return nil, err
		}
	}
	return nil, s.comboFailed(&fails)
}

// emptyAnswer reports why a 2xx answer is not worth keeping ("" = keep it).
// The last seat's answer is always kept, as is a legitimately empty one.
func (s *ChatService) emptyAnswer(res *ChatResult, model string, last bool) string {
	if res.Stream == nil {
		if !last && zeroContent(res.JSON) {
			s.warn("COMBO", "Model %s returned HTTP 200 with zero usable content, falling back to next model", model)
			return "Zero usable content"
		}
		s.info("COMBO", "Model %s succeeded", model)
		return ""
	}
	outcome, finish, stream := peekStream(res.Stream, emptyPeekDeadline)
	res.Stream = stream
	if outcome != peekEmpty {
		s.info("COMBO", "Model %s succeeded", model)
		return ""
	}
	reason := firstNonEmpty(finish, "no-content")
	if last || isNoRetryFinish(finish) {
		why := "last candidate"
		if isNoRetryFinish(finish) {
			why = "no-retry class"
		}
		s.warn("COMBO", "Model %s returned empty (%s) — %s, returning as-is", model, reason, why)
		return ""
	}
	stream.Close()
	s.warn("COMBO", "Model %s returned empty (%s) — falling through to next candidate", model, reason)
	return "empty generation (" + reason + ")"
}

// comboFailures sums up the members that failed.
type comboFailures struct {
	status     int    // of the first failure
	last       *Error // latest failure
	rejected   *Error // first member that refused the request itself
	retryAfter time.Time
}

func (f *comboFailures) add(e *Error, requestScoped bool) {
	if f.status == 0 {
		f.status = e.Status
	}
	f.last = e
	if requestScoped && f.rejected == nil {
		f.rejected = e
	}
	if !e.RetryAfter.IsZero() && (f.retryAfter.IsZero() || e.RetryAfter.Before(f.retryAfter)) {
		f.retryAfter = e.RetryAfter
	}
}

// memberFailed records a member's failure. It returns an error only when the
// combo must stop: an internal fault, or a failure no other member can fix.
func (s *ChatService) memberFailed(ctx context.Context, f *comboFailures, member string, err error) error {
	var ge *Error
	if !errors.As(err, &ge) {
		return err // database, ...: do not mask it
	}
	provider := ""
	if ref, bare := catalog.ParseModelString(member); !bare {
		provider = ref.Provider
		if p, ok, err := s.d.Resolver.Provider(ctx, provider); err == nil && ok {
			provider = p.ID
		}
	}
	d := s.classifier.Classify(ge.Status, ge.Message, 0, provider)
	if !d.ShouldFallback && !d.RequestScoped {
		s.warn("COMBO", "Model %s failed (no fallback) %s", member, statusJSON(ge.Status))
		return ge
	}
	s.logRefusal("CHAT", ge)
	f.add(ge, d.RequestScoped)
	if d.RequestScoped {
		s.warn("COMBO", "Model %s rejected the request (%d), trying next %s", member, ge.Status, statusJSON(ge.Status))
		return nil
	}
	if d.Cooldown > 0 && d.Cooldown <= maxTransientWait && ge.Status >= 502 && ge.Status <= 504 {
		s.info("COMBO", "Model %s transient %d, waiting %dms before next", member, ge.Status, d.Cooldown.Milliseconds())
		select {
		case <-time.After(d.Cooldown):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.warn("COMBO", "Model %s failed, trying next %s", member, statusJSON(ge.Status))
	return nil
}

var resetSuffix = regexp.MustCompile(` \(reset after [^)]*\)$`)

// comboFailed is the client's error once no member answered: the first member
// that refused the request itself names the real cause; otherwise the first
// status, the latest message and the earliest retry time.
func (s *ChatService) comboFailed(f *comboFailures) *Error {
	if f.rejected != nil {
		s.warn("COMBO", "No model served the request; returning the first request-scoped failure (%d)", f.rejected.Status)
		out := *f.rejected
		out.logged = true
		return &out
	}
	if f.last == nil {
		return newError(http.StatusServiceUnavailable, "All combo models unavailable")
	}
	out := *f.last
	out.Status, out.RetryAfter, out.logged = f.status, f.retryAfter, true
	if !f.retryAfter.IsZero() {
		out.Message = resetSuffix.ReplaceAllString(out.Message, "") + " (" + routing.FormatRetryAfter(f.retryAfter, s.d.Clock.Now()) + ")"
	}
	s.warn("COMBO", "All models failed | %s", loggedError(out.Message, ""))
	return &out
}

// runMember serves one combo member: a nested combo or a model string.
func (s *ChatService) runMember(ctx context.Context, req *request, member string, path map[string]bool, later deferFunc) (*ChatResult, error) {
	if path[member] {
		return nil, newError(http.StatusBadRequest, "Circular combo reference")
	}
	nested, err := s.d.Resolver.Combo(ctx, member)
	if err != nil {
		return nil, err
	}
	if nested != nil {
		return s.runCombo(ctx, req, nested, path, later)
	}
	if inj, err := s.d.Resolver.Injected(ctx, member); err != nil {
		return nil, err
	} else if inj != nil {
		own := *req
		s.addOwn(&own, inj)
		req, member = &own, inj.Model
	}
	ref, provider, err := s.d.Resolver.ModelRef(ctx, member)
	if err != nil {
		return nil, toGatewayError(err)
	}
	return s.runSingle(ctx, req, ref, provider)
}

func (s *ChatService) isCombo(ctx context.Context, member string) bool {
	cb, err := s.d.Resolver.Combo(ctx, member)
	return err == nil && cb != nil
}

// ===================== smart =====================

// smartOrder asks a System One decision model which member fits the request
// and keeps a session on its model while the task stays the same. The returned
// func drops the session's model once that model failed.
func (s *ChatService) smartOrder(ctx context.Context, req *request, r comboRun) ([]string, func(string)) {
	policy := routing.ParseSmartPolicy(r.cfg.SmartPolicy, r.cfg.ConfidenceThreshold, r.cfg.SessionSticky)
	now := s.d.Clock.Now()
	session, sticky := "", ""
	if policy.Mode != routing.SmartPerTurn {
		session = upstream.ResolveSessionID(req.cmd.SessionHeaders, req.cmd.Body, "", "", "")
		sticky = s.sticky.Get(r.name, session, r.models, now)
	}

	var decision *routing.SmartDecision
	if policy.NeedsRouter(sticky) {
		decision = s.askRouter(ctx, req, r.models, r.cfg.RouterModel)
	}
	order, chosen := routing.PlanSmart(r.models, sticky, decision, policy)
	switch {
	case chosen != "" && chosen == sticky:
		s.info("COMBO", "smart-router [%s] retained prompt cache model %q", policy.Mode, sticky)
	case chosen != "":
		s.info("COMBO", "smart-router selected %s (confidence: %s)", chosen, decision.ConfidenceText())
		s.sticky.Set(r.name, session, chosen, now)
	case decision == nil || !slices.Contains(r.models, decision.Choice):
		s.info("COMBO", "smart-router no decision, fallback to order: [%s]", strings.Join(r.models, ", "))
	default:
		s.info("COMBO", "smart-router confidence (%s) below threshold (%g), fallback to order: [%s]",
			decision.ConfidenceText(), policy.Threshold, strings.Join(r.models, ", "))
	}
	return order, func(model string) {
		if session != "" && model == chosen {
			s.sticky.Forget(r.name, session) // re-evaluate next turn
		}
	}
}

// askRouter returns the decision model's pick, or nil when there is none: a
// router problem never fails the request.
func (s *ChatService) askRouter(ctx context.Context, req *request, models []string, router string) *routing.SmartDecision {
	router = firstNonEmpty(strings.TrimSpace(router), defaultRouterModel)
	state := clipRunes(strings.TrimSpace(lastUserText(req.cmd.SourceFormat, req.cmd.Body)), 2000)
	if state == "" || len(models) < 2 {
		return nil
	}
	criteria := map[string]any{}
	for _, m := range models {
		criteria[m] = nil // the decision model knows the models by name
	}
	cmd := MediaCommand{Endpoint: EndpointSystemOne, Model: router, Body: JSONBody(map[string]any{
		"state": state,
		"questions": map[string]any{"route": map[string]any{
			"type":         "choice",
			"instructions": "Which of these configured models is the most appropriate for this request?",
			"criteria":     criteria,
		}},
	})}
	ref, p, err := s.mediaRef(ctx, cmd, router)
	if err != nil {
		s.warn("COMBO", "smart-router: unrecognized router model %q", router)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, routerTimeout)
	defer cancel()
	sub := &request{settings: req.settings, keyID: req.keyID, started: s.d.Clock.Now()}
	sub.cmd.Endpoint = "/v1/" + EndpointSystemOne
	res, err := s.mediaSingle(ctx, sub, cmd, ref, p)
	if err != nil {
		s.warn("COMBO", "smart-router: evaluation failed (%s)", loggedError(err.Error(), ""))
		return nil
	}
	defer res.Body.Close()
	var out struct {
		Answers struct {
			Route struct {
				Choice        string         `json:"choice"`
				Confidence    any            `json:"confidence"`
				Probabilities map[string]any `json:"probabilities"`
			} `json:"route"`
		} `json:"answers"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out)
	route := out.Answers.Route
	d := &routing.SmartDecision{Choice: strings.TrimSpace(route.Choice), Probabilities: map[string]float64{}}
	if err != nil || d.Choice == "" {
		s.warn("COMBO", "smart-router: response missing valid route choice")
		return nil
	}
	if c, ok := route.Confidence.(float64); ok {
		d.Confidence = &c
	}
	for k, v := range route.Probabilities {
		if f, ok := v.(float64); ok {
			d.Probabilities[k] = f
		}
	}
	return d
}

// ===================== fusion =====================

type panelAnswer struct {
	model string
	text  string
}

// runFusion asks every member in parallel (non-streaming, no tools), then a
// judge model writes one answer from the anonymized panel. The judge gets the
// client's own request, so streaming and tools still work.
func (s *ChatService) runFusion(ctx context.Context, req *request, cb *combo.Combo, members []string, path map[string]bool,
	rank func(string) int, later deferFunc) (*ChatResult, error) {

	panel, blind := members, []string(nil)
	if later != nil && rank != nil {
		panel = nil
		for _, m := range members {
			if rank(m) == tierUnsupported {
				blind = append(blind, m)
			} else {
				panel = append(panel, m)
			}
		}
	}
	// Seats may finish in any order: keep what each hands back by seat.
	var mu sync.Mutex
	queued := map[string][]comboAttempt{}
	run := func(ctx context.Context, body map[string]any, model string) (*ChatResult, error) {
		sub := *req
		sub.cmd.Body = maps.Clone(body)
		var seat deferFunc
		if later != nil && slices.Contains(panel, model) {
			seat = func(more []comboAttempt) {
				mu.Lock()
				defer mu.Unlock()
				queued[model] = more
			}
		}
		return s.runMember(ctx, &sub, model, path, seat)
	}
	if later != nil {
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			var more []comboAttempt
			for _, m := range panel {
				more = append(more, queued[m]...)
				delete(queued, m)
			}
			if len(blind) > 0 {
				rest := *cb
				rest.Models = blind
				up := maps.Clone(path)
				delete(up, cb.Name)
				more = append(more, comboAttempt{model: cb.Name, lastResort: true, failed: func() {},
					run: func(req *request, _ deferFunc) (*ChatResult, error) { return s.runCombo(ctx, req, &rest, up, nil) }})
			}
			if len(more) > 0 {
				later(more)
			}
		}()
	}

	s.info("CHAT", "Combo %q with %d models (strategy: fusion)", cb.Name, len(panel))
	switch len(panel) {
	case 0:
		return nil, newError(http.StatusBadRequest, "Fusion combo has no models")
	case 1: // nothing to fuse
		return run(ctx, req.cmd.Body, panel[0])
	}
	minPanel, grace, hard := cb.Config.FusionTuning(len(panel))
	judge := firstNonEmpty(cb.Config.JudgeModel, panel[0])
	s.info("FUSION", "Combo %q | panel=%d [%s] | judge=%s | quorum=%d", cb.Name, len(panel), strings.Join(panel, ", "), judge, minPanel)

	answers := s.askPanel(ctx, panelRequest(req.cmd.Body), panel, minPanel, grace, hard, run)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	switch len(answers) {
	case 0:
		s.warn("FUSION", "All panel models failed")
		return nil, newError(http.StatusServiceUnavailable, "All fusion panel models failed")
	case 1:
		s.info("FUSION", "Only %s succeeded — answering directly (no fusion)", answers[0].model)
		return run(ctx, req.cmd.Body, answers[0].model)
	}
	s.info("FUSION", "Judging %d answers with %s", len(answers), judge)
	return run(ctx, appendUserTurn(req.cmd.SourceFormat, maps.Clone(req.cmd.Body), buildJudgePrompt(answers)), judge)
}

// askPanel collects the panel's answers in seat order. Once minPanel calls
// succeeded, stragglers get grace; hard caps the whole wait.
func (s *ChatService) askPanel(ctx context.Context, body map[string]any, panel []string, minPanel int, grace, hard time.Duration,
	run func(context.Context, map[string]any, string) (*ChatResult, error)) []panelAnswer {

	ctx, cancel := context.WithTimeout(ctx, hard)
	defer cancel() // stops the stragglers
	type reply struct {
		seat int
		res  *ChatResult
		err  error
	}
	started := time.Now()
	replies := make(chan reply, len(panel))
	for i, m := range panel {
		go func() {
			res, err := run(ctx, body, m)
			if err == nil && res.Stream != nil { // upstream ignored stream=false
				res.Stream.Close()
				err = errors.New("unexpected stream")
			}
			replies <- reply{i, res, err}
		}()
	}
	texts := make([]string, len(panel))
	seen := make([]bool, len(panel))
	var graceC <-chan time.Time
	ok := 0
collect:
	for range panel {
		select {
		case r := <-replies:
			seen[r.seat] = true
			m := panel[r.seat]
			if r.err != nil {
				s.warn("FUSION", "Panel %s failed: %s", m, loggedError(r.err.Error(), ""))
				continue
			}
			if texts[r.seat] = panelText(r.res.JSON); texts[r.seat] == "" {
				s.warn("FUSION", "Panel %s returned empty content", m)
			} else {
				s.info("FUSION", "Panel %s ok (%d chars)", m, len(texts[r.seat]))
			}
			if ok++; ok >= minPanel && graceC == nil {
				graceC = time.After(grace)
			}
		case <-graceC:
			break collect
		case <-ctx.Done():
			break collect
		}
	}
	s.info("FUSION", "fan-out collected in %dms", time.Since(started).Milliseconds())
	var answers []panelAnswer
	for i, m := range panel {
		if !seen[i] {
			s.warn("FUSION", "Panel %s dropped (straggler/timeout)", m)
		} else if texts[i] != "" {
			answers = append(answers, panelAnswer{model: m, text: texts[i]})
		}
	}
	return answers
}

// panelRequest is the client's request without tools and streaming. Tool turns
// become prose: panel models keep the context but cannot loop on tools.
func panelRequest(body map[string]any) map[string]any {
	out := maps.Clone(body)
	for _, k := range []string{"tools", "tool_choice", "stream_options"} {
		delete(out, k)
	}
	out["stream"] = false
	for _, k := range []string{"messages", "input"} {
		if msgs, ok := out[k].([]any); ok {
			out[k] = flattenToolHistory(msgs)
			break
		}
	}
	return out
}

func flattenToolHistory(msgs []any) []any {
	out := make([]any, 0, len(msgs))
	for _, raw := range msgs {
		m := asMap(raw)
		if m == nil {
			continue
		}
		role := asString(m["role"])
		if role == "tool" || role == "function" {
			out = append(out, map[string]any{"role": "assistant", "content": "[Tool result: " + contentText(m["content"]) + "]"})
			continue
		}
		var names, results, texts []string
		calls, isCall := m["tool_calls"].([]any)
		isCall = isCall && role == "assistant"
		if isCall {
			for _, c := range calls {
				c := asMap(c)
				names = append(names, firstNonEmpty(asString(asMap(c["function"])["name"]), asString(c["name"]), "tool"))
			}
			texts = append(texts, contentText(m["content"]))
		} else {
			for _, b := range asSlice(m["content"]) {
				b := asMap(b)
				switch asString(b["type"]) {
				case "text":
					texts = append(texts, asString(b["text"]))
				case "tool_use":
					names = append(names, firstNonEmpty(asString(b["name"]), "tool"))
				case "tool_result":
					results = append(results, contentText(b["content"]))
				}
			}
		}
		if !isCall && names == nil && results == nil {
			out = append(out, m)
			continue
		}
		var parts []string
		if t := strings.Join(slices.DeleteFunc(texts, func(t string) bool { return t == "" }), "\n"); t != "" {
			parts = append(parts, t)
		}
		if isCall || names != nil {
			parts = append(parts, "[Called tools: "+strings.Join(names, ", ")+"]")
		}
		if results != nil {
			parts = append(parts, "[Tool result: "+strings.Join(results, "\n")+"]")
		}
		m = maps.Clone(m)
		delete(m, "tool_calls")
		m["content"] = strings.Join(parts, "\n")
		out = append(out, m)
	}
	return out
}

func buildJudgePrompt(answers []panelAnswer) string {
	var panel []string
	for i, a := range answers {
		panel = append(panel, fmt.Sprintf("[Source %d]\n%s", i+1, a.text))
	}
	return strings.Join([]string{
		fmt.Sprintf("You are the JUDGE in a model-fusion panel. %d expert models independently answered the user's most recent request. Their responses are below, anonymized by source.", len(answers)),
		"",
		"Do NOT mention that multiple models were used, and do NOT refer to the sources. Produce ONE authoritative final answer addressed directly to the user.",
		"",
		"First, internally analyze the panel along these dimensions: consensus (points most sources agree on — treat as higher-confidence), contradictions (where they disagree — resolve with your own judgment), partial coverage, unique insights only one source surfaced, and blind spots every source missed. Then write the best possible final answer grounded in that analysis — more complete and correct than any single response, with no filler.",
		"",
		"=== PANEL RESPONSES ===",
		strings.Join(panel, "\n\n"),
		"=== END PANEL RESPONSES ===",
		"",
		"Now write the final answer to the user's original request.",
	}, "\n")
}

// appendUserTurn adds a user turn to a client-format body.
func appendUserTurn(f shared.Format, body map[string]any, text string) map[string]any {
	if req := asMap(body["request"]); f == shared.FormatAntigravity && req != nil {
		body["request"] = appendUserTurn(shared.FormatGemini, maps.Clone(req), text)
		return body
	}
	turn := map[string]any{"role": "user", "content": text}
	switch f {
	case shared.FormatGemini:
		body["contents"] = append(slices.Clone(asSlice(body["contents"])), map[string]any{"role": "user", "parts": []any{map[string]any{"text": text}}})
	case shared.FormatOpenAIResponses:
		in, _ := body["input"].([]any)
		if t, ok := body["input"].(string); ok {
			in = []any{map[string]any{"role": "user", "content": t}}
		}
		body["input"] = append(slices.Clone(in), turn)
	default: // openai, claude
		body["messages"] = append(slices.Clone(asSlice(body["messages"])), turn)
	}
	return body
}

// panelText is the assistant text of a finished answer in any client format.
func panelText(b []byte) string {
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return ""
	}
	if r := asMap(v["response"]); r != nil && v["candidates"] == nil { // Antigravity envelope
		v = r
	}
	var parts []string
	if ch := asSlice(v["choices"]); len(ch) > 0 {
		parts = append(parts, contentText(asMap(asMap(ch[0])["message"])["content"]))
	}
	parts = append(parts, contentText(v["content"]))
	if c := asSlice(v["candidates"]); len(c) > 0 {
		for _, p := range asSlice(asMap(asMap(c[0])["content"])["parts"]) {
			parts = append(parts, asString(asMap(p)["text"]))
		}
	}
	for _, o := range asSlice(v["output"]) {
		parts = append(parts, contentText(asMap(o)["content"]))
	}
	text := strings.Join(parts, "")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// ===================== text helpers =====================

// lastUserText returns the text of the last user turn in any client format.
func lastUserText(f shared.Format, body map[string]any) string {
	if f == shared.FormatAntigravity {
		return lastUserText(shared.FormatGemini, asMap(body["request"]))
	}
	switch f {
	case shared.FormatGemini:
		contents := asSlice(body["contents"])
		for i := len(contents) - 1; i >= 0; i-- {
			c := asMap(contents[i])
			if asString(c["role"]) == "model" {
				continue
			}
			var parts []string
			for _, p := range asSlice(c["parts"]) {
				if t := asString(asMap(p)["text"]); t != "" {
					parts = append(parts, t)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
	case shared.FormatOpenAIResponses:
		if s, ok := body["input"].(string); ok {
			return s
		}
		items := asSlice(body["input"])
		for i := len(items) - 1; i >= 0; i-- {
			it := asMap(items[i])
			if asString(it["role"]) == "user" {
				if t := contentText(it["content"]); t != "" {
					return t
				}
			}
		}
	default:
		msgs := asSlice(body["messages"])
		for i := len(msgs) - 1; i >= 0; i-- {
			m := asMap(msgs[i])
			if asString(m["role"]) == "user" {
				if t := contentText(m["content"]); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

// contentText flattens string or typed-part content (OpenAI, Claude, Responses).
func contentText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, p := range v {
			pm := asMap(p)
			switch asString(pm["type"]) {
			case "text", "input_text", "output_text":
				parts = append(parts, asString(pm["text"]))
			case "tool_result":
				parts = append(parts, contentText(pm["content"]))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// clip keeps the start of an error message.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// clipRunes keeps the first n characters.
func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

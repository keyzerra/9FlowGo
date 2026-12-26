package gateway

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

// Capability auto-switch and capacity adapter (9router services/combo.js
// detectRequiredCapabilities/reorderByCapabilities and capacityAdapter.js).
//
// When the current user turn carries media (image, PDF, audio, video), combo
// members that can read it move to the front (stable, so fallback and
// round-robin order hold among equals). When no routed model can read it and
// the operator configured a fallback pool for that capability, the pool's
// capable models are tried first.

// CapsLookup returns known model capabilities ("vision", "pdf", ...), or nil
// when the model is unknown.
type CapsLookup interface {
	Caps(provider, model string) map[string]any
}

// hardCaps are input modalities a model must support to serve the request.
var hardCaps = []string{"vision", "pdf", "audioInput", "videoInput"}

const (
	tierFull = iota
	tierUnsupported
)

// requiredCapabilities scans the trailing user turn (after the last
// assistant/model message) for media. Older media is history and does not
// pin the request to a capable model.
func requiredCapabilities(body map[string]any) map[string]bool {
	req := map[string]bool{}
	for _, v := range []any{body["messages"], body["input"], body["contents"], asMap(body["request"])["contents"]} {
		items := asSlice(v)
		i := len(items) - 1
		for ; i >= 0; i-- {
			if r := asString(asMap(items[i])["role"]); r == "assistant" || r == "model" {
				break
			}
		}
		for _, it := range items[i+1:] {
			scanCapItem(it, req)
		}
	}
	return req
}

func addByMime(mime string, req map[string]bool) {
	switch {
	case strings.HasPrefix(mime, "image/"):
		req["vision"] = true
	case mime == "application/pdf":
		req["pdf"] = true
	case strings.HasPrefix(mime, "audio/"):
		req["audioInput"] = true
	case strings.HasPrefix(mime, "video/"):
		req["videoInput"] = true
	}
}

var dataMime = regexp.MustCompile(`^data:([^;,]+)`)

func scanCapItem(v any, req map[string]bool) {
	m, _ := v.(map[string]any)
	if m == nil {
		return
	}
	if imgs, _ := m["images"].([]any); len(imgs) > 0 { // Ollama
		req["vision"] = true
	}
	atts, ok := m["experimental_attachments"].([]any) // Vercel AI SDK
	if !ok {
		atts, _ = m["attachments"].([]any)
	}
	for _, a := range atts {
		a := asMap(a)
		mime := firstNonEmpty(asString(a["contentType"]), asString(a["mediaType"]))
		if mm := dataMime.FindStringSubmatch(asString(a["url"])); mime == "" && mm != nil {
			mime = mm[1]
		}
		if mime != "" {
			addByMime(mime, req)
		} else if a["url"] != nil || a["data"] != nil {
			req["vision"] = true
		}
	}
	if asString(m["type"]) == "" { // message-level media
		if m["image_url"] != nil || m["image"] != nil {
			req["vision"] = true
		}
		if m["audio_url"] != nil || m["audio"] != nil {
			req["audioInput"] = true
		}
	}
	if s, ok := m["content"].(string); ok {
		switch {
		case strings.Contains(s, "data:image/"):
			req["vision"] = true
		case strings.Contains(s, "data:audio/"):
			req["audioInput"] = true
		case strings.Contains(s, "data:application/pdf"):
			req["pdf"] = true
		}
	}
	var blocks []any
	for _, k := range []string{"content", "parts"} {
		if b, ok := m[k].([]any); ok {
			blocks = append(blocks, b...)
		}
	}
	if t, _ := m["type"].(string); t != "" && t != "message" { // a Responses input item that is itself a block
		blocks = append(blocks, m)
	}
	for _, b := range blocks {
		bm, _ := b.(map[string]any)
		if bm == nil {
			continue
		}
		switch t, _ := bm["type"].(string); t {
		case "image_url", "image", "input_image":
			req["vision"] = true
		case "input_audio", "audio_url", "audio":
			req["audioInput"] = true
		case "input_video", "video_url", "video":
			req["videoInput"] = true
		case "file", "document", "input_file":
			mime := ""
			if f, _ := asMap(bm["input_audio"])["format"].(string); f != "" {
				mime = "audio/" + f
			} else if d, _ := asMap(bm["file"])["file_data"].(string); d != "" {
				if mm := dataMime.FindStringSubmatch(d); mm != nil {
					mime = mm[1]
				}
			} else if mt, _ := asMap(bm["source"])["media_type"].(string); mt != "" {
				mime = mt
			} else if d, _ := bm["file_data"].(string); d != "" {
				if mm := dataMime.FindStringSubmatch(d); mm != nil {
					mime = mm[1]
				}
			}
			if mime != "" {
				addByMime(mime, req)
			} else {
				req["pdf"] = true
			}
		case "tool_result": // Claude tool results may carry images
			if inner, ok := bm["content"].([]any); ok {
				scanCapItem(map[string]any{"content": inner}, req)
			}
		}
		if mt, _ := asMap(bm["inlineData"])["mimeType"].(string); mt != "" {
			addByMime(mt, req)
		}
		if mt, _ := asMap(bm["fileData"])["mimeType"].(string); mt != "" {
			addByMime(mt, req)
		}
	}
}

func hasHard(req map[string]bool) bool {
	for _, c := range hardCaps {
		if req[c] {
			return true
		}
	}
	return false
}

// Name-based vision detection, only ever turning vision on (9router
// providers/visionPatterns.js).
var (
	notVisionName = regexp.MustCompile(`(?i)(^|[-_/:.])(image|img)([-_/:.]|$)|stable-image|gen[0-9]_image|nanobanana|imagine|t2v|i2v|flux|dall|sdxl|diffusion|embed|rerank|guard|moderation|tts|stt|whisper|voice|speech|audio`)
	visionName    = regexp.MustCompile(`(?i)(^|[-_/:.])(vision|vl|vlm|multimodal|omni|visual)([-_/:.]|$)|[0-9]\.[0-9]+v([-_/:.]|$)|(^|[-_/:.])glm-[0-9]+v([-_/:.]|$)|(^|[-_/:.])(llava|pixtral|internvl|cogvlm|minicpm-v|moondream|idefics|fuyu)`)
)

func looksLikeVisionModel(id string) bool {
	return !notVisionName.MatchString(id) && visionName.MatchString(id)
}

// capList names the needed capabilities for the console.
func capList(need map[string]bool) string {
	var out []string
	for _, c := range hardCaps {
		if need[c] {
			out = append(out, c)
		}
	}
	return strings.Join(out, ",")
}

// reads reports whether one provider/model takes every needed input. A model
// nobody has catalogued does not, unless its name says so.
func (s *ChatService) reads(ctx context.Context, ref catalog.ModelRef, provider string, need map[string]bool) bool {
	model, _, _ := translator.SplitThinkingSuffix(ref.Model)
	caps := s.modelCaps(ctx, catalog.Provider{ID: provider}, model)
	for _, c := range hardCaps {
		if need[c] && caps[c] != true && !(c == "vision" && looksLikeVisionModel(ref.Model)) {
			return false
		}
	}
	return true
}

// capabilityRank rates combo members for a request; a nested combo is as good
// as its best member. Combos on path are already being expanded and count for
// nothing.
func (s *ChatService) capabilityRank(ctx context.Context, need, path map[string]bool) func(string) int {
	known := map[string]int{}
	var visit func(id string, seen map[string]bool) int
	visit = func(id string, seen map[string]bool) int {
		if seen[id] || path[id] {
			return tierUnsupported
		}
		seen[id] = true
		if cb, err := s.d.Resolver.Combo(ctx, id); err == nil && cb != nil {
			for _, m := range cb.Models {
				if visit(m, seen) == tierFull {
					return tierFull
				}
			}
			return tierUnsupported
		}
		ref, p, err := s.d.Resolver.ModelRef(ctx, id)
		if err != nil {
			ref, _ = catalog.ParseModelString(id)
			p.ID = ref.Provider
		}
		if s.reads(ctx, ref, p.ID, need) {
			return tierFull
		}
		return tierUnsupported
	}
	return func(id string) int {
		t, ok := known[id]
		if !ok {
			t = visit(id, map[string]bool{})
			known[id] = t
		}
		return t
	}
}

// defaultFallbackModel serves an enabled pool without models of its own
// (9router DEFAULT_FALLBACK_MODEL).
const defaultFallbackModel = "oc/mimo-v2.6-flash-free"

// adapterPool is a capability's fallback pool with defaults applied.
func adapterPool(st settings.Settings, capability string) settings.CapacityPool {
	p := st.CapacityAdapter[capability]
	if st.CapacityAdapter == nil {
		p.Enabled = capability == "vision" || capability == "audioInput"
	}
	models := make([]string, 0, len(p.Models))
	for _, m := range p.Models {
		if m == "oc/mimo-v2.5-free" { // retired default
			m = defaultFallbackModel
		}
		models = append(models, m)
	}
	if len(models) == 0 {
		models = append(models, defaultFallbackModel)
	}
	p.Models = models
	return p
}

// capacityPool returns the fallback models to try before members when none of
// them can read the request: every enabled pool in capability order, filtered
// to models that can read it and that the key may use.
func (s *ChatService) capacityPool(ctx context.Context, st settings.Settings, key *access.APIKey, members []string, rank func(string) int) []string {
	if rank == nil || slices.ContainsFunc(members, func(m string) bool { return rank(m) == tierFull }) {
		return nil
	}
	var models []string
	for _, c := range hardCaps {
		p := adapterPool(st, c)
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !slices.Contains(members, m) && !slices.Contains(models, m) && rank(m) == tierFull && (key == nil || s.keyAllows(ctx, key, m)) {
				models = append(models, m)
			}
		}
	}
	return models
}

func (s *ChatService) keyAllows(ctx context.Context, key *access.APIKey, member string) bool {
	if cb, err := s.d.Resolver.Combo(ctx, member); err == nil && cb != nil {
		return s.permits(ctx, key, access.Target{Combo: cb.Name})
	}
	ref, _, err := s.d.Resolver.ModelRef(ctx, member)
	return err == nil && s.permits(ctx, key, access.Target{Model: ref})
}

// runAdapted serves a single-model request whose model cannot read the
// request's media through the capacity pool, the model itself coming last. It
// reports false when the pool has nothing to offer.
func (s *ChatService) runAdapted(ctx context.Context, req *request, modelStr string) (*ChatResult, bool, error) {
	need := requiredCapabilities(req.cmd.Body)
	if !hasHard(need) {
		return nil, false, nil
	}
	rank := s.capabilityRank(ctx, need, nil)
	pool := s.capacityPool(ctx, req.settings, req.key, []string{modelStr}, rank)
	if len(pool) == 0 {
		return nil, false, nil
	}
	strategy := routing.ComboFallback
	for _, c := range hardCaps {
		if p := adapterPool(req.settings, c); need[c] && p.Enabled {
			if p.RoundRobin {
				strategy = routing.ComboRoundRobin
			}
			break
		}
	}
	models := append(slices.Clone(pool), modelStr)
	s.info("CHAT", "Capacity adapter for [%s] on %q → trying %s", capList(need), modelStr, strings.Join(models, ", "))
	res, err := s.tryCombo(ctx, req, comboRun{name: modelStr, models: models, strategy: strategy, sticky: 1, need: need, rank: rank,
		run: func(req *request, model string, _ deferFunc) (*ChatResult, error) {
			if model != modelStr {
				req = s.fitContext(ctx, req, model)
			}
			return s.runMember(ctx, req, model, nil, nil)
		}})
	return res, true, err
}

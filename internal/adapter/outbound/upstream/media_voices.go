package upstream

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// TTS voice listing (call.Media = tts, call.Action = "voices"), from 9router
// src/app/api/media-providers/tts/*/voices and src/lib/ttsVoices.js.
// Output: {languages:[{code,name,voices}], byLang:{code:{...}}, voices:[...]};
// with call.Headers["lang"] only that language's voices are kept.
// The names come from locale_names.json, Node's Intl.DisplayNames("en").

//go:embed locale_names.json
var localeNamesJSON []byte

var localeNames = sync.OnceValue(func() (n struct{ Languages, Regions map[string]string }) {
	_ = json.Unmarshal(localeNamesJSON, &n)
	return n
})

func langName(code string) string { return firstNonEmpty(localeNames().Languages[code], code) }

func countryName(code string) string {
	return firstNonEmpty(localeNames().Regions[strings.ToUpper(code)], code)
}

type voice = map[string]any

func (r *mediaReq) voices(ctx context.Context) (*port.UpstreamResponse, error) {
	var list []voice
	var err error
	switch r.call.Provider.ID {
	case "elevenlabs":
		list, err = r.elevenVoices(ctx)
	case "deepgram":
		list, err = r.deepgramVoices(ctx)
	case "inworld":
		list, err = r.inworldVoices(ctx)
	case "minimax", "minimax-cn", "minimax-tts":
		list, err = r.minimaxVoices(ctx)
	case "edge-tts":
		list, err = r.edgeVoices(ctx)
	case "local-device":
		list, err = localDeviceVoices(ctx)
	default:
		return nil, badRequest("Provider '%s' does not support voice listing", r.call.Provider.ID)
	}
	if err != nil {
		return nil, err
	}
	return jsonResult(groupVoices(list, r.call.Headers["lang"]))
}

func groupVoices(list []voice, lang string) map[string]any {
	byLang := map[string]map[string]any{}
	seen := map[string]bool{}
	flat := []any{}
	for _, v := range list {
		code, _ := v["lang"].(string)
		if code == "" {
			code = "en"
			v["lang"] = code
		}
		if lang != "" && code != lang {
			continue
		}
		id, _ := v["id"].(string)
		if seen[code+"\x00"+id] {
			continue
		}
		seen[code+"\x00"+id] = true
		v["langName"] = langName(code)
		if c, _ := v["country"].(string); c != "" {
			v["countryName"] = countryName(c)
		}
		g := byLang[code]
		if g == nil {
			g = map[string]any{"code": code, "name": langName(code), "voices": []any{}}
			byLang[code] = g
		}
		g["voices"] = append(g["voices"].([]any), v)
		flat = append(flat, v)
	}
	codes := make([]string, 0, len(byLang))
	for c := range byLang {
		codes = append(codes, c)
	}
	sort.Slice(codes, func(i, j int) bool {
		if codes[i] == "Custom" || codes[j] == "Custom" {
			return codes[j] == "Custom" && codes[i] != "Custom"
		}
		return langName(codes[i]) < langName(codes[j])
	})
	langs := []any{}
	out := map[string]any{}
	for _, c := range codes {
		langs = append(langs, byLang[c])
		out[c] = byLang[c]
	}
	return map[string]any{"languages": langs, "byLang": out, "voices": flat}
}

func (r *mediaReq) voiceGet(ctx context.Context, u string, h map[string]string) (map[string]any, error) {
	hdr := http.Header{}
	hdr.Set("Accept", "application/json")
	for k, v := range h {
		hdr.Set(k, v)
	}
	return r.getJSONHeaders(ctx, u, hdr)
}

func (r *mediaReq) getJSONHeaders(ctx context.Context, u string, h http.Header) (map[string]any, error) {
	resp, b, err := r.do(ctx, http.MethodGet, u, h, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "invalid JSON from " + r.call.Provider.ID}
	}
	return m, nil
}

func (r *mediaReq) elevenVoices(ctx context.Context) ([]voice, error) {
	j, err := r.voiceGet(ctx, "https://api.elevenlabs.io/v1/voices", map[string]string{"xi-api-key": r.call.Secret})
	if err != nil {
		return nil, err
	}
	var out []voice
	for _, it := range arr(j["voices"]) {
		v := obj(it)
		labels := obj(v["labels"])
		primary := firstNonEmpty(str(labels, "language"), "en")
		mk := func(code string) voice {
			return voice{"id": str(v, "voice_id"), "name": str(v, "name"), "gender": str(labels, "gender"), "lang": code,
				"category": str(v, "category"), "free_users_allowed": str(v, "category") == "premade" || v["is_owner"] == true}
		}
		out = append(out, mk(primary))
		for _, vl := range arr(v["verified_languages"]) {
			if c := str(obj(vl), "language"); c != "" && c != primary {
				out = append(out, mk(c))
			}
		}
	}
	return out, nil
}

func (r *mediaReq) deepgramVoices(ctx context.Context) ([]voice, error) {
	j, err := r.voiceGet(ctx, "https://api.deepgram.com/v1/models", map[string]string{"Authorization": "Token " + r.call.Secret})
	if err != nil {
		return nil, err
	}
	var out []voice
	for _, it := range arr(j["tts"]) {
		m := obj(it)
		id := firstNonEmpty(str(m, "canonical_name"), str(m, "name"))
		gender := ""
		for _, t := range arr(obj(m["metadata"])["tags"]) {
			if t == "masculine" || t == "feminine" {
				gender = t.(string)
				break
			}
		}
		langs := arr(m["languages"])
		if len(langs) == 0 {
			parts := strings.Split(str(m, "canonical_name"), "-")
			langs = []any{firstNonEmpty(parts[len(parts)-1], "en")}
		}
		for _, l := range langs {
			if c, ok := l.(string); ok {
				out = append(out, voice{"id": id, "name": firstNonEmpty(str(m, "name"), id), "gender": gender, "lang": c})
			}
		}
	}
	return out, nil
}

func (r *mediaReq) inworldVoices(ctx context.Context) ([]voice, error) {
	j, err := r.voiceGet(ctx, "https://api.inworld.ai/tts/v1/voices", map[string]string{"Authorization": "Basic " + r.call.Secret})
	if err != nil {
		return nil, err
	}
	var out []voice
	for _, it := range arr(j["voices"]) {
		v := obj(it)
		langs := arr(v["languages"])
		if len(langs) == 0 {
			langs = []any{"en"}
		}
		for _, l := range langs {
			if c, ok := l.(string); ok {
				out = append(out, voice{"id": str(v, "voiceId"), "name": firstNonEmpty(str(v, "displayName"), str(v, "voiceId")), "gender": str(v, "gender"), "lang": c})
			}
		}
	}
	return out, nil
}

func (r *mediaReq) minimaxVoices(ctx context.Context) ([]voice, error) {
	u := "https://api.minimax.io/v1/get_voice"
	if r.call.Provider.ID == "minimax-cn" {
		u = "https://api.minimaxi.com/v1/get_voice"
	}
	vt := firstNonEmpty(r.call.Headers["voice_type"], "all")
	j, err := r.postJSON(ctx, u, map[string]any{"voice_type": vt}, nil)
	if err != nil {
		return nil, err
	}
	base := obj(j["base_resp"])
	if base == nil {
		base = obj(j["baseResp"])
	}
	if c, ok := num(base, "status_code"); ok && c != 0 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(str(base, "status_msg"), "MiniMax voice API error")}
	}
	groups := []struct{ key, label string }{{"system_voice", "System"}, {"voice_cloning", "Cloned"}, {"voice_generation", "Generated"}, {"music_generation", "Music"}}
	var out []voice
	for _, g := range groups {
		for _, it := range arr(j[g.key]) {
			v := obj(it)
			id := firstNonEmpty(str(v, "voice_id"), str(v, "voiceId"))
			if id == "" {
				continue
			}
			name := firstNonEmpty(str(v, "voice_name"), str(v, "voiceName"), id)
			lang := "Custom"
			if g.key == "system_voice" {
				if i := strings.Index(id, "_"); i > 0 {
					lang = id[:i]
				}
			} else {
				name += " · " + g.label
			}
			out = append(out, voice{"id": id, "name": name, "lang": lang, "category": g.key})
		}
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i]["name"].(string) < out[k]["name"].(string) })
	return out, nil
}

var sayVoiceRe = regexp.MustCompile(`^(\S.*?)\s{2,}([a-z]{2})_([A-Z]{2})`)

// The token is the public one of Edge's read-aloud feature.
const edgeVoicesURL = "https://speech.platform.bing.com/consumer/speech/synthesize/readaloud/voices/list?trustedclienttoken=6A5AA1D4EAFF4E9FB37E23D68491D6F4"

func (r *mediaReq) edgeVoices(ctx context.Context) ([]voice, error) {
	hdr := http.Header{}
	hdr.Set("User-Agent", edgeTTSUA)
	resp, b, err := r.do(ctx, http.MethodGet, edgeVoicesURL, hdr, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Edge TTS voices fetch failed: " + resp.Status}
	}
	var raw []struct{ ShortName, FriendlyName, Locale, Gender string }
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Edge TTS voices: invalid answer"}
	}
	list := make([]voice, 0, len(raw))
	for _, v := range raw {
		lang, country, _ := strings.Cut(v.Locale, "-")
		name := v.FriendlyName
		if name == "" {
			name = v.ShortName
		}
		name = strings.ReplaceAll(strings.Replace(name, "Microsoft ", "", 1), " Online (Natural) - ", " (")
		list = append(list, voice{"id": v.ShortName, "name": name, "locale": v.Locale, "lang": lang, "country": country, "gender": v.Gender})
	}
	return list, nil
}

func localDeviceVoices(ctx context.Context) ([]voice, error) {
	if runtime.GOOS != "darwin" {
		return []voice{}, nil
	}
	out, err := exec.CommandContext(ctx, "say", "-v", "?").Output()
	if err != nil {
		return []voice{}, nil
	}
	var list []voice
	for _, line := range strings.Split(string(out), "\n") {
		m := sayVoiceRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := strings.TrimSpace(m[1])
		list = append(list, voice{"id": name, "name": name, "locale": m[2] + "-" + m[3], "lang": m[2], "country": m[3], "gender": ""})
	}
	return list, nil
}

// ttsModels lists a provider's live TTS models (call.Action = "tts-models"),
// from 9router src/app/api/media-providers/tts/elevenlabs/models.
func (r *mediaReq) ttsModels(ctx context.Context) (*port.UpstreamResponse, error) {
	if r.call.Provider.ID != "elevenlabs" {
		return nil, badRequest("Provider '%s' has no live TTS model list", r.call.Provider.ID)
	}
	hdr := http.Header{}
	hdr.Set("Accept", "application/json")
	hdr.Set("xi-api-key", r.call.Secret)
	resp, b, err := r.do(ctx, http.MethodGet, "https://api.elevenlabs.io/v1/models", hdr, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var list []any
	if json.Unmarshal(b, &list) != nil {
		var j map[string]any
		_ = json.Unmarshal(b, &j)
		list = arr(j["models"])
	}
	out := []any{}
	for _, it := range list {
		m := obj(it)
		if isEmptyJS(m["can_do_text_to_speech"]) || m["can_do_text_to_speech"] == false || m["requires_alpha_access"] == true {
			continue
		}
		if id := str(m, "model_id"); id != "" {
			out = append(out, map[string]any{"id": id, "name": firstNonEmpty(str(m, "name"), id), "type": "tts"})
		}
	}
	return jsonResult(map[string]any{"models": out})
}

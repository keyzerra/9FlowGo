package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// media.json is generated from the 9router JS registry
// (open-sse/providers/registry/*.js): every provider's embeddingConfig,
// imageConfig, ttsConfig, sttConfig, videoConfig, searchConfig, fetchConfig
// and searchViaChat. Browser-cookie, subscription-piggyback and
// client-impersonating providers are left out.
//
//go:embed media.json
var mediaJSON []byte

type mediaEntry struct {
	ID       string `json:"id"`
	Alias    string `json:"alias"`
	Name     string `json:"name"`
	AuthType string `json:"authType"`
	NoAuth   bool   `json:"noAuth"`
	Fallback string `json:"credentialFallback"`
	Models   []struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		Transport string   `json:"transport"`
		Params    []string `json:"params"`
	} `json:"models"`
	Media map[string]json.RawMessage `json:"media"`
}

// mediaIDMap renames JS provider ids that are spelled differently here.
var mediaIDMap = map[string]string{}

// mediaOptions are connection options some media providers need.
var mediaOptions = map[string][]string{
	"cloudflare-ai":        {"accountId"},
	"aws-polly":            {"region", "accessKeyId", "sessionToken"},
	"google-pse":           {"cx"},
	"linkup":               {"depth"},
	"xquik":                {"queryType"},
	"selfhosted-embedding": {"baseUrl"},
	"selfhosted-stt":       {"baseUrl"},
	"selfhosted-tts":       {"baseUrl"},
	"searxng":              {"baseUrl"},
	"huggingface":          {"baseUrl"},
	"vertex":               {"project", "location"},
	"ollama-local":         {"baseUrl"},
	"comfyui":              {"baseUrl"},
	"sdwebui":              {"baseUrl"},
	"coqui":                {"baseUrl"},
	"tortoise":             {"baseUrl"},
}

// localNoAuth are self-hosted services that need no key.
var localNoAuth = map[string]bool{
	"comfyui": true, "sdwebui": true, "coqui": true, "tortoise": true,
	"local-device": true, "searxng": true, "ollama-local": true,
	"edge-tts": true, "google-tts": true,
}

// mergeMedia attaches media configs to existing providers and adds
// media-only providers (search engines, TTS vendors, ...).
func mergeMedia(ps []catalog.Provider) ([]catalog.Provider, error) {
	var entries []mediaEntry
	if err := json.Unmarshal(mediaJSON, &entries); err != nil {
		return nil, fmt.Errorf("parse media.json: %w", err)
	}
	idx := map[string]int{}
	for i, p := range ps {
		idx[p.ID] = i
	}
	for _, e := range entries {
		id := e.ID
		if m, ok := mediaIDMap[id]; ok {
			id = m
		}
		media := map[string]catalog.MediaConfig{}
		for kind, raw := range e.Media {
			var c catalog.MediaConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, fmt.Errorf("media.json %s/%s: %w", e.ID, kind, err)
			}
			var ms struct {
				Models []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"models"`
			}
			if json.Unmarshal(raw, &ms) == nil {
				for _, m := range ms.Models {
					if m.ID != "" {
						c.Models = append(c.Models, catalog.Model{ID: m.ID, Name: m.Name, Kind: kind})
					}
				}
			}
			media[kind] = c
		}
		var extra []catalog.Model
		for _, m := range e.Models {
			name := m.Name
			if name == "" {
				name = m.ID
			}
			extra = append(extra, catalog.Model{ID: m.ID, Name: name, Kind: m.Kind, Transport: m.Transport, Params: m.Params})
		}
		if i, ok := idx[id]; ok {
			p := &ps[i]
			if p.Media == nil {
				p.Media = map[string]catalog.MediaConfig{}
			}
			for k, v := range media {
				p.Media[k] = v
			}
			// Only media models are added; the chat list stays as it is. One
			// that does both (Gemini 2.5 chats and transcribes) is listed twice,
			// for chat first.
			chats := map[string]bool{}
			for _, m := range extra {
				chats[m.ID] = chats[m.ID] || m.Kind == "" || m.Kind == "llm"
			}
			var mm, both []catalog.Model
			for _, m := range extra {
				switch {
				case m.Kind == "" || m.Kind == "llm" || m.Kind == catalog.KindSystemOne:
				case chats[m.ID]:
					both = append(both, m)
				default:
					mm = append(mm, m)
				}
			}
			p.Models = append(mergeModels(p.Models, mm), both...)
			p.Options = mergeOptions(p.Options, mediaOptions[id])
			continue
		}
		alias := e.Alias
		if alias == id {
			alias = ""
		}
		p := catalog.Provider{
			ID: id, Alias: alias, Name: e.Name, Auth: catalog.AuthBearer, Media: media, Models: extra,
			NoAuth:  e.NoAuth || localNoAuth[id] || strings.EqualFold(e.AuthType, "none"),
			Options: mediaOptions[id], CredentialFallback: e.Fallback,
		}
		idx[id] = len(ps)
		ps = append(ps, p)
	}
	applySystemOne(ps) // with the upstream ids media.json leaves out
	return ps, nil
}

func mergeOptions(a, b []string) []string {
	seen := map[string]bool{}
	for _, o := range a {
		seen[o] = true
	}
	for _, o := range b {
		if !seen[o] {
			a = append(a, o)
			seen[o] = true
		}
	}
	return a
}

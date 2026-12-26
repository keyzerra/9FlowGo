package clitools

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"
)

func TestOpenClawAgentDirModels(t *testing.T) {
	s, f := newSvc()
	if runtime.GOOS == "windows" {
		s.Env.Home = "C:/h" // absolute only with a drive
	}
	home := s.Env.Home
	coderDir := home + "/agents/coder"
	f.m[home+"/.openclaw/openclaw.json"] = []byte(`{"agents":{"list":[
		{"id":"coder","agentDir":"` + coderDir + `"},
		{"id":"writer","agentDir":"~/agents/writer"},
		{"id":"nodir"}]}}`)
	f.m[coderDir+"/models.json"] = []byte(`{"providers":{"other":{"baseUrl":"x"}}}`)
	st, err := s.Apply(context.Background(), "openclaw", Params{BaseURL: "http://localhost:20128", APIKey: "sk-k",
		Models: []string{"cc/claude-opus"}, AgentModels: map[string]string{"coder": "gh/gpt-5"}})
	if err != nil {
		t.Fatal(err)
	}
	var coder struct {
		Providers map[string]struct {
			BaseURL, APIKey, API string
			Models               []struct{ ID, Name string }
		}
	}
	if err := json.Unmarshal(f.m[coderDir+"/models.json"], &coder); err != nil {
		t.Fatal(err)
	}
	r := coder.Providers[ProviderKey]
	if _, kept := coder.Providers["other"]; !kept || r.BaseURL != "http://localhost:20128/v1" || r.APIKey != "sk-k" ||
		r.API != "openai-completions" || len(r.Models) != 1 || r.Models[0].ID != "gh/gpt-5" || r.Models[0].Name != "gpt-5" {
		t.Fatalf("coder models.json: %s", f.m[coderDir+"/models.json"])
	}
	if _, ok := f.m[home+"/agents/writer/models.json"]; !ok {
		t.Fatal("~/ agentDir not expanded")
	}
	var models []string
	for _, a := range st.Agents {
		models = append(models, a.ID+"="+a.Model)
	}
	want := map[string]bool{"coder=gh/gpt-5": true, "writer=cc/claude-opus": true, "nodir=": true}
	if len(models) != 3 {
		t.Fatalf("agents: %v", models)
	}
	for _, m := range models {
		if !want[m] {
			t.Fatalf("agents: %v", models)
		}
	}
}

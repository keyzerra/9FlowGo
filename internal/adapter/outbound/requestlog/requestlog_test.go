package requestlog

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestSessionFilesAndRedaction(t *testing.T) {
	l := &Logger{Dir: t.TempDir(), Keep: 2}
	s := l.Start(shared.FormatClaude, shared.FormatOpenAI, "acme/m:1")
	s.Client("/v1/messages", map[string]any{"messages": []any{map[string]any{"type": "thinking", "signature": "SECRET-SIG"}}})
	s.Target("acme", []byte(`{"model":"m"}`))
	r := s.ProviderStream(io.NopCloser(strings.NewReader("data: {\"x\":1,\"encrypted_content\":\"ENC\"}\n\ndata: [DONE]\n")))
	_, _ = io.ReadAll(r)
	r.Close()
	dirs, _ := os.ReadDir(l.Dir)
	if len(dirs) != 1 || !strings.HasPrefix(dirs[0].Name(), "claude_openai_acme-m-1_") {
		t.Fatalf("dirs = %v", dirs)
	}
	dir := filepath.Join(l.Dir, dirs[0].Name())
	c, _ := os.ReadFile(filepath.Join(dir, "1_req_client.json"))
	p, _ := os.ReadFile(filepath.Join(dir, "5_res_provider.txt"))
	if strings.Contains(string(c), "SECRET-SIG") || strings.Contains(string(p), "ENC") || !strings.Contains(string(p), "[DONE]") {
		t.Fatalf("redaction failed:\n%s\n%s", c, p)
	}
	if info, _ := os.Stat(filepath.Join(dir, "1_req_client.json")); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	for i := 0; i < 4; i++ {
		l.Start(shared.FormatOpenAI, shared.FormatOpenAI, "m"+string(rune('a'+i)))
	}
	dirs, _ = os.ReadDir(l.Dir)
	if len(dirs) > 3 {
		t.Fatalf("not pruned: %d", len(dirs))
	}
}

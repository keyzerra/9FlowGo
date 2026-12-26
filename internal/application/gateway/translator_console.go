package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Translator console (from 9router src/app/api/translator/{translate,send}).
// An operator pastes a client request and walks it through the pipeline:
// detect → client format to OpenAI → OpenAI to the provider format and the
// built upstream request → send it with the provider's first active account.

// DetectFormat guesses a request body's wire format from its shape
// (open-sse/services/provider.js detectFormat).
func DetectFormat(body map[string]any) shared.Format {
	msgs, hasMsgs := body["messages"].([]any)
	if in, ok := body["input"].(string); !truthy(body["messages"]) {
		if _, list := body["input"].([]any); list || ok && in != "" {
			return shared.FormatOpenAIResponses
		}
	}
	if truthy(asMap(body["request"])["contents"]) && body["userAgent"] == "antigravity" {
		return shared.FormatAntigravity
	}
	if _, ok := body["contents"].([]any); ok {
		return shared.FormatGemini
	}
	// Fields only OpenAI has.
	for _, k := range []string{"stream_options", "response_format", "logit_bias", "user"} {
		if truthy(body[k]) {
			return shared.FormatOpenAI
		}
	}
	for _, k := range []string{"logprobs", "top_logprobs", "n", "presence_penalty", "frequency_penalty"} {
		if _, ok := body[k]; ok {
			return shared.FormatOpenAI
		}
	}
	if !hasMsgs {
		return shared.FormatOpenAI
	}
	_, hasSystem := body["system"]
	model, _ := body["model"].(string)
	if len(msgs) > 0 && !strings.Contains(model, "/") {
		parts, _ := asMap(msgs[0])["content"].([]any)
		if len(parts) > 0 && asMap(parts[0])["type"] == "text" {
			if truthy(body["system"]) || truthy(body["anthropic_version"]) {
				return shared.FormatClaude
			}
			var claude, openai, tool bool
			for _, x := range parts {
				part := asMap(x)
				switch part["type"] {
				case "image":
					claude = claude || asMap(part["source"])["type"] == "base64"
				case "image_url":
					openai = openai || truthy(asMap(part["image_url"])["url"])
				case "tool_use", "tool_result":
					tool = true
				}
			}
			switch {
			case claude:
				return shared.FormatClaude
			case openai:
				return shared.FormatOpenAI
			case tool:
				return shared.FormatClaude
			}
		}
	}
	if hasSystem || truthy(body["anthropic_version"]) {
		return shared.FormatClaude
	}
	return shared.FormatOpenAI
}

// consoleModel resolves the model of a pasted request. Unlike a real request
// it never fails: a combo has no provider, an unknown provider stays as typed.
func (s *ChatService) consoleModel(ctx context.Context, body map[string]any) (provider, model any, p catalog.Provider) {
	p = catalog.Provider{Format: shared.FormatOpenAI, Executor: catalog.ExecutorHTTP}
	name, _ := body["model"].(string)
	if name == "" {
		return nil, nil, p
	}
	prefix, rest, qualified := strings.Cut(name, "/")
	if !qualified {
		if _, err := s.d.Resolver.Combos.GetByName(ctx, name); err == nil {
			return nil, name, p
		}
	}
	if !qualified || prefix != "" && rest != "" {
		if ref, p, err := s.d.Resolver.ModelRef(ctx, name); err == nil {
			return p.ID, ref.Model, p
		}
	}
	if qualified {
		p.ID = prefix
		return prefix, rest, p
	}
	return nil, name, p
}

// ownFormats are wire formats 9FlowGo builds in the executor, by the name the
// original shows.
var ownFormats = map[string]string{catalog.ExecutorGeminiCLI: "gemini-cli", catalog.ExecutorCommandCode: "commandcode", catalog.ExecutorVertex: "vertex"}

// ConsoleDetect is step 1: resolve the model and the two formats.
func (s *ChatService) ConsoleDetect(ctx context.Context, body map[string]any) (map[string]any, error) {
	provider, model, p := s.consoleModel(ctx, body)
	format := string(p.Format)
	if name, ok := ownFormats[p.Executor]; ok {
		format = name
	}
	return map[string]any{"provider": provider, "model": model, "sourceFormat": DetectFormat(body), "targetFormat": format}, nil
}

// streams reads the stream flag: only an explicit false turns it off.
func streams(body map[string]any) bool { return body["stream"] != false }

// ConsoleToOpenAI is step 2: translate the client body to OpenAI format.
func (s *ChatService) ConsoleToOpenAI(ctx context.Context, body map[string]any) (map[string]any, error) {
	_, m, p := s.consoleModel(ctx, body)
	model, _ := m.(string)
	p.Format, p.Executor = shared.FormatOpenAI, catalog.ExecutorHTTP
	src := DetectFormat(body)
	out, err := s.consoleTranslate(ctx, p, src, model, nil, body)
	if err == nil && src == shared.FormatOpenAI {
		out["model"] = body["model"] // already in this format: nothing to rename
	}
	return out, err
}

// consoleTranslate turns a pasted body into p's format the way attempt does
// for a real request.
func (s *ChatService) consoleTranslate(ctx context.Context, p catalog.Provider, src shared.Format, model string,
	conn *connection.Connection, body map[string]any) (map[string]any, error) {

	level, hasLevel := "", false
	if !ownSuffix[p.Executor] {
		model, level, hasLevel = translator.SplitThinkingSuffix(model)
	}
	body = maps.Clone(body)
	body["model"] = model
	if hasLevel {
		translator.SetThinkingLevel(src, body, level)
	}
	client := maps.Clone(body)
	out, err := s.d.Translator.TranslateRequest(src, p.Format, model, body, streams(body))
	if err != nil {
		return nil, fmt.Errorf("%w: translate request: %v", shared.ErrInvalid, err)
	}
	out = s.shapeForModel(p, src, p.Format, model, level, client, out, s.modelCaps(ctx, p, model))
	if p.Format == shared.FormatOpenAI {
		injectReasoningContent(p.ID, model, out)
	}
	out, _ = finalizeClaude(p, p.Format, conn, out, "")
	return out, nil
}

func (s *ChatService) consoleTarget(ctx context.Context, provider string) (catalog.Provider, *connection.Connection, error) {
	p, ok, err := s.d.Resolver.Provider(ctx, provider)
	if err != nil {
		return p, nil, err
	}
	if !ok {
		return p, nil, fmt.Errorf("%w: No active connection for provider: %s", shared.ErrInvalid, provider)
	}
	p = p.ForSource(p.Format, "")
	if p.NoAuth {
		return p, nil, nil
	}
	conns, err := s.d.Connections.ListByProvider(ctx, p.ID)
	if err != nil {
		return p, nil, err
	}
	for _, c := range conns {
		if c.Active {
			if c.NeedsRefresh(s.d.Clock.Now(), RefreshLead) {
				if r, err := s.refresh(ctx, p, c.ID, c.AccessToken); err == nil {
					c = r
				}
			}
			return p, c, nil
		}
	}
	return p, nil, fmt.Errorf("%w: No active connection for provider: %s", shared.ErrInvalid, provider)
}

// ConsoleBuild is step 3: translate an OpenAI body to the provider format
// and return the upstream request as it would be sent (secrets redacted).
func (s *ChatService) ConsoleBuild(ctx context.Context, provider, model string, body map[string]any) (map[string]any, error) {
	p, conn, err := s.consoleTarget(ctx, provider)
	if err != nil {
		return nil, err
	}
	stream := streams(body)
	b, err := s.consoleTranslate(ctx, p, shared.FormatOpenAI, model, conn, body)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(b)
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	call := s.upstreamCall(ctx, &request{settings: st, internal: true}, p, model, conn)
	call.Body, call.Stream, call.Action = raw, stream, port.ActionDryRun
	resp, err := s.d.Executor.Execute(ctx, call)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.Status >= 400 {
		return nil, newError(resp.Status, "%s", extractErrorMessage(out))
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// ConsoleSend sends a provider-format body with the provider's first active
// account and returns the raw upstream answer (one refresh on 401/403).
func (s *ChatService) ConsoleSend(ctx context.Context, provider, model string, body map[string]any) (*port.UpstreamResponse, error) {
	p, conn, err := s.consoleTarget(ctx, provider)
	if err != nil {
		return nil, err
	}
	stream := streams(body)
	raw, _ := json.Marshal(body)
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	send := func(c *connection.Connection) (*port.UpstreamResponse, error) {
		call := s.upstreamCall(ctx, &request{settings: st, internal: true}, p, model, c)
		call.Body, call.Stream = raw, stream
		return s.d.Executor.Execute(ctx, call)
	}
	resp, err := send(conn)
	if err == nil && (resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden) && conn != nil && conn.RefreshToken != "" {
		if c, rerr := s.refresh(ctx, p, conn.ID, conn.AccessToken); rerr == nil {
			resp.Body.Close()
			resp, err = send(c)
		}
	}
	if err != nil {
		cancel()
		msg := err.Error()
		if conn != nil && conn.Secret() != "" {
			msg = strings.ReplaceAll(msg, conn.Secret(), "[redacted]")
		}
		return nil, newError(http.StatusInternalServerError, "%s", msg)
	}
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

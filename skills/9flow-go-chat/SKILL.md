---
name: 9flow-go-chat
description: Chat and code generation through 9FlowGo in OpenAI, Anthropic, Responses or Gemini format, with streaming and tools. Use for any LLM call through 9FlowGo.
---

# Chat

Pick the wire format your client already speaks; 9FlowGo translates to the provider.

| Format | Endpoint |
|---|---|
| OpenAI Chat Completions | `POST /v1/chat/completions` |
| Anthropic Messages | `POST /v1/messages` (token count: `/v1/messages/count_tokens`) |
| OpenAI Responses | `POST /v1/responses` |
| Gemini | `POST /v1beta/models/{model}:generateContent` / `:streamGenerateContent` |
| Ollama | `POST /v1/api/chat` |

```bash
curl $FLOWGO_URL/v1/chat/completions \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-5","messages":[{"role":"user","content":"Hello"}],"stream":true}'
```

- `model` is `provider/model`, an alias, or a combo name (combos fall back across models).
- `stream: true` returns Server-Sent Events in the same format as the request.
- Tools / function calling and images in messages are passed through and translated.
- The model that served the request is in the `X-Routed-Model` response header when it differs.

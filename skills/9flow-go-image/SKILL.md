---
name: 9flow-go-image
description: Generate images through 9FlowGo (OpenAI-compatible images API) with any configured image provider.
---

# Image generation

`POST /v1/images/generations`

```bash
curl $FLOWGO_URL/v1/images/generations \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-image-1","prompt":"a lighthouse at dusk","size":"1024x1024","n":1}'
```

Response: `{"created":…, "data":[{"b64_json":"…"} or {"url":"…"}]}`.

- List image models: `GET /v1/models/image`.
- `?response_format=binary` returns the first image as raw bytes.
- Provider-specific fields (quality, style, seed, …) are forwarded when the provider supports them.

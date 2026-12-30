---
name: 9flow-go-video
description: Generate videos through 9FlowGo (xAI, OpenRouter, Vertex Veo). Creation returns a job id; poll it until the video is ready.
---

# Video generation

1. Create: `POST /v1/videos/generations` (also `edits`, `extensions`).

```bash
curl -i $FLOWGO_URL/v1/videos/generations \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"model":"xai/grok-imagine-video","prompt":"waves on a beach, slow pan"}'
```

The answer holds the job id, and the `X-Connection-Id` header names the account that created it.

2. Poll: `GET /v1/videos/{id}?provider=<provider id>` (default `xai`) and send back `X-Connection-Id`:

```bash
curl "$FLOWGO_URL/v1/videos/$ID?provider=xai" \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "X-Connection-Id: $CONN"
```

Repeat every few seconds until the status is done; the result has the video URL.

- List video models: `GET /v1/models/video`.
- A failed creation is not retried automatically (it may already be billed).

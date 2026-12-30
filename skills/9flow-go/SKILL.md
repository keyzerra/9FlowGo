---
name: 9flow-go
description: Entry point for 9FlowGo, a local or remote AI gateway with OpenAI-compatible REST for chat, images, speech, transcription, embeddings, video, web search and web fetch. Use when the user mentions 9FlowGo, FLOWGO_URL, or wants AI calls without per-provider code. This skill covers setup and lists the capability skills.
---

# 9FlowGo

One API key, many providers, automatic account and combo fallback.

## Setup

```bash
export FLOWGO_URL="http://localhost:20128"   # or the tunnel / server URL
export FLOWGO_KEY="sk-..."                    # Dashboard → API keys (when keys are required)
```

Every call: `${FLOWGO_URL}/v1/...` with `Authorization: Bearer ${FLOWGO_KEY}`.

Check it is up: `curl $FLOWGO_URL/health` → `{"status":"ok"}`

## Discover models

```bash
curl -H "Authorization: Bearer $FLOWGO_KEY" $FLOWGO_URL/v1/models            # chat models, combos, aliases
curl -H "Authorization: Bearer $FLOWGO_KEY" $FLOWGO_URL/v1/models/image      # also: tts, stt, embedding, video, web
curl -H "Authorization: Bearer $FLOWGO_KEY" $FLOWGO_URL/v1/models/openai/gpt-5   # one model
```

Use `data[].id` as the `model` field. Combos have `owned_by: "combo"`.

## Capability skills

Fetch the skill for the capability you need:

| Capability | Skill |
|---|---|
| Chat / code generation | `${FLOWGO_URL}/skills/9flow-go-chat/SKILL.md` |
| Image generation | `${FLOWGO_URL}/skills/9flow-go-image/SKILL.md` |
| Text-to-speech | `${FLOWGO_URL}/skills/9flow-go-tts/SKILL.md` |
| Speech-to-text | `${FLOWGO_URL}/skills/9flow-go-stt/SKILL.md` |
| Embeddings | `${FLOWGO_URL}/skills/9flow-go-embeddings/SKILL.md` |
| Video generation | `${FLOWGO_URL}/skills/9flow-go-video/SKILL.md` |
| Web search | `${FLOWGO_URL}/skills/9flow-go-web-search/SKILL.md` |
| Web fetch (URL → markdown) | `${FLOWGO_URL}/skills/9flow-go-web-fetch/SKILL.md` |

## Errors

- 401: set or renew `FLOWGO_KEY`.
- 403: the key is restricted and does not allow that model.
- 404 / 400 on `model`: pick an id from `/v1/models/<kind>`.
- 503 "all accounts unavailable": wait for `Retry-After` or add another account.

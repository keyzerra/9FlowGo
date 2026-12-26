---
name: 9flow-go-stt
description: Transcribe audio through 9FlowGo (OpenAI-compatible audio/transcriptions) with Whisper, Groq, Deepgram, AssemblyAI, Gemini and other configured providers.
---

# Speech-to-text

`POST /v1/audio/transcriptions` (multipart form)

```bash
curl $FLOWGO_URL/v1/audio/transcriptions \
  -H "Authorization: Bearer $FLOWGO_KEY" \
  -F model=openai/whisper-1 -F file=@meeting.mp3 -F response_format=json
```

Response: `{"text":"…"}` (or the provider's verbose shape when requested).

- List STT models: `GET /v1/models/stt`.
- Optional fields: `language`, `prompt`, `temperature`, `response_format`.

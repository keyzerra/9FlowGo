---
name: 9flow-go-tts
description: Text-to-speech through 9FlowGo (OpenAI-compatible audio/speech) with OpenAI, ElevenLabs, Deepgram, MiniMax and other configured voices.
---

# Text-to-speech

`POST /v1/audio/speech` returns audio bytes.

```bash
curl $FLOWGO_URL/v1/audio/speech \
  -H "Authorization: Bearer $FLOWGO_KEY" -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-4o-mini-tts","input":"Hello there","voice":"alloy","response_format":"mp3"}' \
  -o hello.mp3
```

- List TTS models: `GET /v1/models/tts`.
- List a provider's voices: `GET /v1/audio/voices?provider=elevenlabs` (also `deepgram`, `inworld`, `minimax`, `local-device`).

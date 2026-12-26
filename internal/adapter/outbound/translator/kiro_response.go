package translator

// Port of 9router open-sse/translator/response/kiro-to-openai.js and
// kiro-to-claude.js.
//
// Neither file sees raw Kiro EventStream frames: the executor
// (upstream/kiro.go, transformEventStreamToSSE in the original) already parses
// the binary frames and emits OpenAI chat.completion.chunk objects, with the
// client's own tool names restored. So "kiro → openai" forwards those chunks
// unchanged, and "kiro → claude" is the ordinary OpenAI → Claude conversion —
// which is what kiro-to-claude.js re-implements inline. Registering the
// identity here lets the shared pipeline do both.
func kiroToOpenAIResponse(v map[string]any, _ string) map[string]any { return v }

func openAIToKiroResponse(v map[string]any, _ string) map[string]any { return v }

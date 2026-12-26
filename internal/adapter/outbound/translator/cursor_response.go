package translator

// Port of 9router open-sse/translator/response/cursor-to-openai.js.
//
// There is nothing to translate: the Cursor executor already emits OpenAI
// chat.completion / chat.completion.chunk objects (upstream/cursor.go turns the
// protobuf frames into them), so the original registers a passthrough, as Kiro
// does. CursorToOpenAIResponse exists so the direction is declared in Go too,
// and so a chunk that is already OpenAI-shaped is recognised rather than
// rewritten.
func CursorToOpenAIResponse(chunk map[string]any) map[string]any {
	if chunk == nil {
		return nil
	}
	// Both shapes the executor produces pass through unchanged, and so does
	// anything else — the original's final fallback.
	return chunk
}

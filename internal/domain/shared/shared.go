// Package shared holds the shared kernel used by every bounded context:
// API formats, domain errors and the clock abstraction.
package shared

import (
	"errors"
	"time"
)

// Format is an API dialect spoken by a client or an upstream provider.
type Format string

const (
	FormatOpenAI          Format = "openai"
	FormatOpenAIResponses Format = "openai-responses"
	FormatClaude          Format = "claude"
	FormatGemini          Format = "gemini"
	// FormatAntigravity is Gemini wrapped in the Cloud Code envelope
	// ({project, model, request} / {response}).
	FormatAntigravity Format = "antigravity"
	// FormatKiro is AWS CodeWhisperer's GenerateAssistantResponse wire
	// (conversationState + AWS EventStream answers).
	FormatKiro Format = "kiro"
	// FormatCursor is Cursor's IDE wire: the executor receives OpenAI-shaped
	// messages already rewritten by the openai-to-cursor translator.
	FormatCursor Format = "cursor"
)

// Valid reports whether f is a format the system knows about.
func (f Format) Valid() bool {
	switch f {
	case FormatOpenAI, FormatOpenAIResponses, FormatClaude, FormatGemini, FormatAntigravity, FormatKiro, FormatCursor:
		return true
	}
	return false
}

// Domain errors. Adapters map them to transport-level status codes.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalid      = errors.New("invalid")
	ErrConflict     = errors.New("conflict")
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	// ErrUnavailable: a dependency (external program or service) failed.
	ErrUnavailable = errors.New("unavailable")
	// ErrTooManyRequests: a rate limit rejected the call.
	ErrTooManyRequests = errors.New("too many requests")
)

// Clock abstracts time so domain rules can be tested deterministically.
type Clock interface {
	Now() time.Time
}

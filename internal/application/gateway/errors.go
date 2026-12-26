package gateway

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Error is a gateway failure with the status to return to the client.
type Error struct {
	Status     int
	Message    string
	RetryAfter time.Time // optional
	// Upstream is true when the error came from the provider (vs. the gateway).
	Upstream bool
	logged   bool // already on the console
	// Shape is the JSON body the endpoint answers errors with.
	Shape ErrorShape
	// KeyCode marks a refusal of the client key itself ("key_expired",
	// "quota_exceeded"): clients must not retry it.
	KeyCode string
}

// ErrorShape selects the body of an OpenAI-format error.
type ErrorShape int

const (
	ShapeFull    ErrorShape = iota // {message, type, code}
	ShapeMessage                   // {message}: every account is locked
	ShapeStatus                    // {message, code: <HTTP status>}: web search
)

func (e *Error) Error() string { return fmt.Sprintf("%d: %s", e.Status, e.Message) }

func newError(status int, format string, a ...any) *Error {
	return &Error{Status: status, Message: fmt.Sprintf(format, a...)}
}

// innerMessage unwraps a message that is itself a JSON error (Google AI plan).
func innerMessage(m string) string {
	var v struct {
		Message string `json:"message"`
	}
	if strings.HasPrefix(m, "{") && json.Unmarshal([]byte(m), &v) == nil && v.Message != "" {
		return v.Message
	}
	return m
}

// extractErrorMessage pulls a readable message out of an upstream error body.
// It understands OpenAI ({"error":{"message"}}), Anthropic ({"error":{"message"}},
// "type":"error") and plain {"message"} / {"error":"..."} shapes.
func extractErrorMessage(body []byte) string {
	var v map[string]any
	if err := json.Unmarshal(body, &v); err == nil {
		switch e := v["error"].(type) {
		case map[string]any:
			if m, ok := e["message"].(string); ok && m != "" {
				return innerMessage(m)
			}
		case string:
			if e != "" {
				return innerMessage(e)
			}
		}
		if m, ok := v["message"].(string); ok && m != "" {
			return m
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

// Package injection holds the instructions 9FlowGo adds to chat requests: for
// every model, or for one model that is then offered under a name of its own.
package injection

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Injection is one set of instructions.
type Injection struct {
	ID string `json:"id"`
	// Name labels a global injection. With a model it is what clients send as
	// the model name.
	Name string `json:"name"`
	// Model is the "provider/model" it builds on; empty means every request.
	Model   string `json:"model"`
	Prompt  string `json:"prompt"`
	Enabled bool   `json:"enabled"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Global reports whether it applies to every request.
func (i Injection) Global() bool { return i.Model == "" }

const (
	maxName   = 64
	maxPrompt = 100_000
)

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Normalize trims the fields and checks them.
func (i *Injection) Normalize() error {
	i.Name, i.Model, i.Prompt = strings.TrimSpace(i.Name), strings.TrimSpace(i.Model), strings.TrimSpace(i.Prompt)
	switch {
	case i.Name == "":
		return fmt.Errorf("%w: enter a name", shared.ErrInvalid)
	case len(i.Name) > maxName:
		return fmt.Errorf("%w: the name is longer than %d characters", shared.ErrInvalid, maxName)
	case i.Prompt == "":
		return fmt.Errorf("%w: enter the instructions", shared.ErrInvalid)
	case len(i.Prompt) > maxPrompt:
		return fmt.Errorf("%w: the instructions are longer than %d characters", shared.ErrInvalid, maxPrompt)
	case i.Global():
		return nil
	case !modelName.MatchString(i.Name):
		return fmt.Errorf("%w: a model name has only letters, digits, dots, dashes and underscores", shared.ErrInvalid)
	case !strings.Contains(i.Model, "/"):
		return fmt.Errorf("%w: choose a model of a provider, not a combo", shared.ErrInvalid)
	}
	return nil
}

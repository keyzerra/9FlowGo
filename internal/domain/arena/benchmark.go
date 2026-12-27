package arena

import (
	"fmt"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Benchmark is how one model did in a suite of tasks whose answers can be
// checked. Only the latest run of a model is kept.
type Benchmark struct {
	Model string    `json:"model"`
	At    time.Time `json:"at"`
	Suite string    `json:"suite"` // results of different suites cannot be compared
	Tasks []Task    `json:"tasks"`
}

// Task is the result of one of them. The answer itself is not kept.
type Task struct {
	ID     string `json:"id"`
	Passed bool   `json:"passed"`
	Answer
}

const maxTasks = 200

// Validate checks a run before it is stored.
func (b Benchmark) Validate() error {
	switch {
	case b.Model == "":
		return fmt.Errorf("%w: the model is required", shared.ErrInvalid)
	case b.Suite == "":
		return fmt.Errorf("%w: the suite is required", shared.ErrInvalid)
	case len(b.Tasks) == 0 || len(b.Tasks) > maxTasks:
		return fmt.Errorf("%w: a run has 1 to %d tasks", shared.ErrInvalid, maxTasks)
	}
	seen := map[string]bool{}
	for _, t := range b.Tasks {
		if t.ID == "" || seen[t.ID] {
			return fmt.Errorf("%w: every task needs an id of its own", shared.ErrInvalid)
		}
		seen[t.ID] = true
		if t.Ms < 0 || t.TTFTMs < 0 || t.Tokens < 0 {
			return fmt.Errorf("%w: measurements cannot be negative", shared.ErrInvalid)
		}
	}
	return nil
}

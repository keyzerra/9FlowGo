// Package clock provides the system clock adapter.
package clock

import "time"

// System is the real wall clock.
type System struct{}

func (System) Now() time.Time { return time.Now().UTC() }

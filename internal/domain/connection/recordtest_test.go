package connection

import (
	"testing"
	"time"
)

// A passed test makes the account usable at once, as in the original.
func TestPassedTestClearsLocks(t *testing.T) {
	now := time.Now()
	c := &Connection{}
	c.CoolDown("m", now.Add(time.Hour), 2, 401, "Invalid key", now)
	c.RecordTest(true, "", 200, now)
	if c.Status != StatusActive || c.LastError != "" || c.LastErrorStatus != 0 || c.BackoffLevel != 0 || len(c.Locks) != 0 {
		t.Errorf("%+v", c)
	}
	c.RecordTest(false, "no", 401, now)
	if c.Status != StatusError || len(c.Locks) != 0 {
		t.Errorf("%+v", c)
	}
}

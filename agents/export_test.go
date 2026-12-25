package agents

import (
	"testing"
	"time"
)

var (
	ClearanceTools = clearanceTools
	PlanDecided    = planDecided
)

func SetRunTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	original := runTimeout
	runTimeout = d
	t.Cleanup(func() { runTimeout = original })
}

package commands

import "testing"

func TestClearanceCronConvertsWIBToUTC(t *testing.T) {
	if got := clearanceCron([]int{6, 15, 17}); got != "0 23,8,10 * * *" {
		t.Errorf("expected the hours in UTC, got %q", got)
	}
}

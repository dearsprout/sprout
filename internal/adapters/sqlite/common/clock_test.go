package common

import (
	"testing"
	"time"
)

func TestWakeOnClockDiscontinuity(t *testing.T) {
	start := time.Now()
	if clockJump(start, start.Add(200*time.Millisecond)) || !clockJump(start, start.Add(-time.Hour)) || !clockJump(start, start.Add(8*time.Hour)) {
		t.Fatal("wrong clock discontinuity classification")
	}
}

package main

import (
	"errors"
	"testing"
)

func TestRunSafeRecoversTopLevelPanic(t *testing.T) {
	err := runSafe(func() error {
		panic("unexpected top-level crash")
	})
	if !errors.Is(err, errTopLevelPanicked) {
		t.Fatalf("runSafe() = %v, want %v", err, errTopLevelPanicked)
	}
}

package deer_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// TestDeerConcurrentIncrementsPreserveExactTotals covers both shapes that share
// the one account+month storage key: many concurrent commands from the same
// user, and many different users updating the same month value. Every increment
// must survive, so the final stored totals are exact instead of "roughly right".
func TestDeerConcurrentIncrementsPreserveExactTotals(t *testing.T) {
	renderer := &deerFakeRenderer{text: "渲染不可用", err: errors.New("render unavailable")}
	harness := newDeerHarness(t, nil, renderer, nil, nil, nil)

	const (
		sameUserWorkers = 20
		sameUserRounds  = 10
		otherUsers      = 8
		otherRounds     = 25
	)
	var wait sync.WaitGroup
	for worker := 0; worker < sameUserWorkers; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for round := 0; round < sameUserRounds; round++ {
				if err := harness.manager.HandleEvent(context.Background(), deerGroupEvent(10, 100, 20, "鹿")); err != nil {
					t.Errorf("same-user HandleEvent() error = %v", err)
				}
			}
		}()
	}
	for worker := 0; worker < otherUsers; worker++ {
		userID := int64(100 + worker)
		wait.Add(1)
		go func() {
			defer wait.Done()
			for round := 0; round < otherRounds; round++ {
				if err := harness.manager.HandleEvent(context.Background(), deerGroupEvent(10, 101, userID, "鹿")); err != nil {
					t.Errorf("multi-user HandleEvent() error = %v", err)
				}
			}
		}()
	}
	wait.Wait()

	record, found := harness.month(10, "2026-11")
	if !found {
		t.Fatal("concurrent increments wrote no month record")
	}
	if got := record.Users["20"].Days["16"]; got != int64(sameUserWorkers*sameUserRounds) {
		t.Fatalf("same-user total = %d, want %d", got, sameUserWorkers*sameUserRounds)
	}
	for worker := 0; worker < otherUsers; worker++ {
		key := fmt.Sprint(100 + worker)
		if got := record.Users[key].Days["16"]; got != int64(otherRounds) {
			t.Fatalf("user %s total = %d, want %d", key, got, otherRounds)
		}
	}
}

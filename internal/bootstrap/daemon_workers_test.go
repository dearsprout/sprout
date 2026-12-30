package bootstrap

import (
	"errors"
	"slices"
	"testing"
)

func TestGenerationWorkersAndCleanup(t *testing.T) {
	var g generation
	var closed []int
	for i := range 3 {
		g.onClose(func() { closed = append(closed, i) })
	}
	g.close()
	if !slices.Equal(closed, []int{2, 1, 0}) {
		t.Fatal(closed)
	}
	failure := errors.New("worker stopped")
	workers := workerSet{func() error { return nil }, func() error { return failure }, func() error { return nil }}
	var results []error
	for err := range workers.start() {
		results = append(results, err)
	}
	if len(results) != len(workers) || !slices.Contains(results, failure) {
		t.Fatal(results)
	}
}

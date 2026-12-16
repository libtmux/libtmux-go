//go:build !race

package tmuxq_test

import (
	"slices"
	"testing"

	"github.com/libtmux/libtmux-go/tmuxq"
)

func TestQueryAllocationsAreBounded(t *testing.T) {
	records := makeBenchRecords(1000)
	predicate := compiledIndirectPredicate()
	var never tmuxq.Filter[benchRecord] = benchNeverFilter{}
	neverPredicate, err := never.Predicate()
	if err != nil {
		t.Fatalf("Predicate() error = %v", err)
	}

	if allocs := testing.AllocsPerRun(20, func() {
		matches := tmuxq.Where(records, predicate)
		if len(matches) != 500 {
			t.Fatalf("len(matches) = %d, want 500", len(matches))
		}
	}); allocs > 2 {
		t.Fatalf("Where(1000 records) allocs = %v, want <= 2", allocs)
	}

	if allocs := testing.AllocsPerRun(20, func() {
		if _, ok := tmuxq.First(records, neverPredicate); ok {
			t.Fatal("First() unexpectedly matched")
		}
	}); allocs > 1 {
		t.Fatalf("First(1000 records) allocs = %v, want <= 1", allocs)
	}

	if allocs := testing.AllocsPerRun(20, func() {
		if _, err := tmuxq.ExactlyOne(records, neverPredicate); err == nil {
			t.Fatal("ExactlyOne() unexpectedly succeeded")
		}
	}); allocs > 1 {
		t.Fatalf("ExactlyOne(1000 records) allocs = %v, want <= 1", allocs)
	}

	if allocs := testing.AllocsPerRun(20, func() {
		count := 0
		for range tmuxq.WhereSeq(slices.Values(records), predicate) {
			count++
		}
		if count != 500 {
			t.Fatalf("WhereSeq count = %d, want 500", count)
		}
	}); allocs > 1 {
		t.Fatalf("WhereSeq(1000 records) allocs = %v, want <= 1", allocs)
	}
}

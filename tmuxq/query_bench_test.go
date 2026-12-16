package tmuxq_test

import (
	"slices"
	"testing"

	"github.com/libtmux/libtmux-go/tmuxq"
)

type benchRecord struct {
	id      int
	active  bool
	payload string
}

type benchEvenActiveFilter struct{}

func (benchEvenActiveFilter) Predicate() (func(*benchRecord) bool, error) {
	return func(record *benchRecord) bool {
		return record.active
	}, nil
}

func makeBenchRecords(n int) []benchRecord {
	records := make([]benchRecord, n)
	for i := range records {
		records[i] = benchRecord{
			id:      i,
			active:  i%2 == 0,
			payload: "pane",
		}
	}
	return records
}

//go:noinline
func compiledIndirectPredicate() func(*benchRecord) bool {
	return func(record *benchRecord) bool {
		return record.active
	}
}

func BenchmarkWhere(b *testing.B) {
	records := makeBenchRecords(1000)
	predicate := compiledIndirectPredicate()
	b.ReportAllocs()
	for b.Loop() {
		matches := tmuxq.Where(records, predicate)
		if len(matches) != 500 {
			b.Fatalf("len(matches) = %d, want 500", len(matches))
		}
	}
}

func BenchmarkMatching(b *testing.B) {
	records := makeBenchRecords(1000)
	filter := benchEvenActiveFilter{}
	b.ReportAllocs()
	for b.Loop() {
		matches, err := tmuxq.Matching(records, filter)
		if err != nil || len(matches) != 500 {
			b.Fatalf("Matching = (%d, %v), want (500, nil)", len(matches), err)
		}
	}
}

func BenchmarkWhereSeq(b *testing.B) {
	records := makeBenchRecords(1000)
	predicate := compiledIndirectPredicate()
	b.ReportAllocs()
	for b.Loop() {
		count := 0
		for range tmuxq.WhereSeq(slices.Values(records), predicate) {
			count++
		}
		if count != 500 {
			b.Fatalf("count = %d, want 500", count)
		}
	}
}

func BenchmarkFirstMissAll(b *testing.B) {
	records := makeBenchRecords(1000)
	var never tmuxq.Filter[benchRecord] = benchNeverFilter{}
	predicate, err := never.Predicate()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := tmuxq.First(records, predicate); ok {
			b.Fatal("unexpected match")
		}
	}
}

type benchNeverFilter struct{}

func (benchNeverFilter) Predicate() (func(*benchRecord) bool, error) {
	return func(record *benchRecord) bool {
		return record.id < 0
	}, nil
}

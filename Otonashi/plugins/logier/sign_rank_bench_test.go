package logier

// sign_rank_bench_test.go keeps the old full-sort implementation next to the
// production single-pass count so the rank change has a same-input measurement
// rather than an unverified claim. It is test-only code and never called by the
// plugin.

import (
	"fmt"
	"sort"
	"strconv"
	"testing"
)

func benchmarkBoard(size int) signBoard {
	board := signBoard{Favor: make(map[string]int, size)}
	for i := 0; i < size; i++ {
		board.Favor[strconv.FormatInt(int64(1000+i), 10)] = (i * 7) % 200
	}
	return board
}

func rankOfSorting(board signBoard, userID int64) int {
	type member struct {
		id    int64
		favor int
	}
	members := make([]member, 0, len(board.Favor))
	for raw, favor := range board.Favor {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			continue
		}
		members = append(members, member{id: id, favor: favor})
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].favor != members[j].favor {
			return members[i].favor > members[j].favor
		}
		return members[i].id < members[j].id
	})
	for index, entry := range members {
		if entry.id == userID {
			return index + 1
		}
	}
	return 0
}

func TestRankOfMatchesFullSortOrder(t *testing.T) {
	board := benchmarkBoard(64)
	board.Favor["bad"] = 100
	board.Favor["-3"] = 60
	for id := int64(1000); id < 1064; id++ {
		if got, want := rankOf(board, id), rankOfSorting(board, id); got != want {
			t.Fatalf("rankOf(%d) = %d, full sort = %d", id, got, want)
		}
	}
	if rankOf(board, 9999) != 0 {
		t.Fatal("missing member must have rank 0")
	}
}

func BenchmarkRankOfCount5000(b *testing.B) {
	board := benchmarkBoard(5000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rankOf(board, 2500) == 0 {
			b.Fatal("unexpected rank")
		}
	}
}

func BenchmarkRankOfSort5000(b *testing.B) {
	board := benchmarkBoard(5000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rankOfSorting(board, 2500) == 0 {
			b.Fatal("unexpected rank")
		}
	}
}

func BenchmarkRankOfCount5000Tie(b *testing.B) {
	board := signBoard{Favor: make(map[string]int, 5000)}
	for i := 0; i < 5000; i++ {
		board.Favor[fmt.Sprintf("%d", 1000+i)] = 42
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rankOf(board, 2500) == 0 {
			b.Fatal("unexpected rank")
		}
	}
}

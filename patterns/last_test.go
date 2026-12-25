package patterns_test

import (
	"errors"
	"runtime"
	"slices"
	"testing"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

// itself measures an item by its own value.
func itself(v int) patterns.Size { return patterns.Size(v) }

func TestLast(t *testing.T) {
	for _, tt := range []struct {
		cmd   gloo.Command[int, int]
		name  string
		input []int
		want  []int
	}{
		{name: "L1 the last items", cmd: patterns.Last[int](2), input: []int{1, 2, 3, 4}, want: []int{3, 4}},
		{name: "L1 one item", cmd: patterns.Last[int](1), input: []int{1, 2}, want: []int{2}},
		{name: "L1 as many as the input", cmd: patterns.Last[int](2), input: []int{1, 2}, want: []int{1, 2}},
		{name: "L1 more than the input", cmd: patterns.Last[int](5), input: []int{1, 2}, want: []int{1, 2}},
		{name: "L1 no input", cmd: patterns.Last[int](2)},
		{name: "L2 zero", cmd: patterns.Last[int](0), input: []int{1, 2}},
		{name: "L2 negative", cmd: patterns.Last[int](-1), input: []int{1, 2}},
		{name: "L5 exactly the limit", cmd: patterns.LastSize(7, itself), input: []int{9, 3, 4}, want: []int{3, 4}},
		{name: "L5 over the limit", cmd: patterns.LastSize(6, itself), input: []int{9, 3, 4}, want: []int{3, 4}},
		{name: "L5 one item is enough", cmd: patterns.LastSize(4, itself), input: []int{9, 3, 4}, want: []int{4}},
		{name: "L5 less than the limit", cmd: patterns.LastSize(99, itself), input: []int{9, 3, 4}, want: []int{9, 3, 4}},
		{name: "L5 a large item drops several", cmd: patterns.LastSize(5, itself), input: []int{1, 1, 1, 9}, want: []int{9}},
		{name: "L2 size zero", cmd: patterns.LastSize(0, itself), input: []int{1, 2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			observe(tt.cmd, gloo.StreamOf(tt.input...)).check(t, tt.want)
			observe(tt.cmd, gloo.StreamOf(tt.input...)).check(t, tt.want)
		})
	}
}

func TestLastReportsOnlyTheUpstreamError(t *testing.T) {
	errUpstream := errors.New("upstream broke")
	observe(patterns.Last[int](2), errStream([]int{1, 2, 3}, errUpstream)).check(t, nil, errUpstream)
}

func TestLastOfZeroStopsAnEndlessUpstream(t *testing.T) {
	done := make(chan struct{})
	observe(patterns.Last[int](0), countUp{done: done}.Stream(t.Context())).check(t, nil)
	waitClosed(t, done, "Last(0)")
}

// L4: 256 MiB pass through, and the last 2 of them are kept. The peak is
// measured on the way, before the end of the input frees anything.
func TestLastMemoryDependsOnN(t *testing.T) {
	const items, itemSize = 256, 1 << 20
	var peak uint64
	produced := 0
	source := gloo.Pipe(patterns.Take[int](items), patterns.Map(func(int) ([]byte, error) {
		produced++
		if produced%16 == 0 {
			var stats runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&stats)
			peak = max(peak, stats.HeapAlloc)
		}
		return make([]byte, itemSize), nil
	}))
	last := gloo.Pipe(source, patterns.Last[[]byte](2))
	sizes := gloo.Pipe(last, patterns.Map(func(b []byte) (int, error) { return len(b), nil }))
	observe(sizes, countUp{done: make(chan struct{})}.Stream(t.Context())).check(t, []int{itemSize, itemSize})
	if limit := uint64(items * itemSize / 2); peak > limit {
		t.Errorf("peak heap = %d MiB, want below %d MiB", peak>>20, limit>>20)
	}
}

// FuzzLast compares Last and LastSize with the slice expressions that define them.
func FuzzLast(f *testing.F) {
	f.Add([]byte{1, 2, 3}, 2)
	f.Add([]byte{}, 1)
	f.Add([]byte{200, 1, 1}, 3)
	f.Fuzz(func(t *testing.T, input []byte, n int) {
		want := slices.Clone(input)
		if n < len(want) {
			want = want[len(want)-max(n, 0):]
		}
		observe(patterns.Last[byte](patterns.Count(n)), gloo.StreamOf(input...)).check(t, want)

		size := func(b byte) patterns.Size { return patterns.Size(b) + 1 }
		start, total := len(input), patterns.Size(0)
		for start > 0 && total < patterns.Size(n) {
			start--
			total += size(input[start])
		}
		observe(patterns.LastSize(patterns.Size(n), size), gloo.StreamOf(input...)).check(t, input[start:])
	})
}

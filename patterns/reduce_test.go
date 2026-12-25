package patterns_test

import (
	"errors"
	"testing"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

func TestReduce(t *testing.T) {
	join := patterns.Reduce("start", func(text string, item int) string { return text + string(rune('0'+item)) })
	for _, tt := range []struct {
		name  string
		want  string
		input []int
	}{
		{name: "R1 each item in order", input: []int{1, 2, 3}, want: "start123"},
		{name: "R2 no input", want: "start"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			observe(join, gloo.StreamOf(tt.input...)).check(t, []string{tt.want})
			observe(join, gloo.StreamOf(tt.input...)).check(t, []string{tt.want})
		})
	}
}

func TestReduceReportsOnlyTheUpstreamError(t *testing.T) {
	errUpstream := errors.New("upstream broke")
	count := patterns.Reduce(0, func(n, _ int) int { return n + 1 })
	observe(count, errStream([]int{1, 2}, errUpstream)).check(t, nil, errUpstream)
}

package patterns_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

// textLines is Lines with text at both ends.
func textLines() gloo.Command[string, string] {
	encode := patterns.Map(func(s string) ([]byte, error) { return []byte(s), nil })
	decode := patterns.Map(func(b []byte) (string, error) { return string(b), nil })
	return gloo.Pipe(gloo.Pipe(encode, patterns.Lines()), decode)
}

func TestLines(t *testing.T) {
	for _, tt := range []struct {
		name  string
		input []string
		want  []string
	}{
		{name: "N1 one chunk", input: []string{"a\nb\n"}, want: []string{"a", "b"}},
		{name: "N1 a line in three chunks", input: []string{"a", "b", "c\nd\n"}, want: []string{"abc", "d"}},
		{name: "N1 a newline as a chunk", input: []string{"a", "\n", "b", "\n"}, want: []string{"a", "b"}},
		{name: "N1 blank lines", input: []string{"\n\n", "\n"}, want: []string{"", "", ""}},
		{name: "N1 empty chunks", input: []string{"", "a", "", "\n", ""}, want: []string{"a"}},
		{name: "N2 no last newline", input: []string{"a\nb"}, want: []string{"a", "b"}},
		{name: "N2 no text", input: []string{""}},
		{name: "N2 no chunks"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			observe(textLines(), gloo.StreamOf(tt.input...)).check(t, tt.want)
			observe(textLines(), gloo.StreamOf(tt.input...)).check(t, tt.want)
		})
	}
}

func TestLinesSendsTheTextBeforeAnError(t *testing.T) {
	errUpstream := errors.New("upstream broke")
	observe(textLines(), errStream([]string{"a\nb"}, errUpstream)).check(t, []string{"a", "b"}, errUpstream)
}

// N4: the first lines arrive while the upstream is endless, and the upstream
// stops when nothing more is needed.
func TestLinesSendsEachLineAsItArrives(t *testing.T) {
	done := make(chan struct{})
	chunks := patterns.Map(func(int) (string, error) { return "a\nb", nil })
	cmd := gloo.Pipe(gloo.Pipe(chunks, textLines()), patterns.Take[string](3))
	observe(cmd, countUp{done: done}.Stream(t.Context())).check(t, []string{"a", "ba", "ba"})
	waitClosed(t, done, "Lines")
}

// The consumer has stopped before the first line, so the output has no text, and
// its only error is the reason of the stop.
func TestLinesSendsNothingAfterTheConsumerStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	lines := patterns.Lines().Execute(ctx, gloo.StreamOf([]byte("a\nrest")))
	got, err := lines.Collect()
	if len(got) != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("got %q, %v, want no lines and %v", got, err, context.Canceled)
	}
}

func TestLinesLeavesTheChunksUnchanged(t *testing.T) {
	buffer := []byte("ab\ncd")
	chunks := gloo.StreamOf(buffer[:4:5], []byte("X\n"))
	observe(
		patterns.Map(func(b []byte) (string, error) { return string(b), nil }),
		patterns.Lines().Execute(t.Context(), chunks),
	).
		check(t, []string{"ab", "cX"})
	if string(buffer) != "ab\ncd" {
		t.Errorf("buffer = %q, want it unchanged", buffer)
	}
}

// FuzzLines cuts text in two places, and compares the lines with those of the
// whole text.
func FuzzLines(f *testing.F) {
	f.Add("a\nb\n", 1, 2)
	f.Add("no newline", 0, 4)
	f.Add("\n\n", 1, 1)
	f.Fuzz(func(t *testing.T, text string, a, b int) {
		want := strings.Split(text, "\n")
		if want[len(want)-1] == "" {
			want = want[:len(want)-1]
		}
		cuts := []int{min(max(a, 0), len(text)), min(max(b, 0), len(text))}
		slices.Sort(cuts)
		input := gloo.StreamOf(text[:cuts[0]], text[cuts[0]:cuts[1]], text[cuts[1]:])
		observe(textLines(), input).check(t, want)
	})
}

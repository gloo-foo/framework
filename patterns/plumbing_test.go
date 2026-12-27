package patterns_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/destel/rill"
	"github.com/spf13/afero"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

// run executes cmd over input built from a slice and returns the collected
// results, failing the test on any pipeline error. Shared by the pattern tests
// in this package.
func run[In, Out any](t *testing.T, input []In, cmd gloo.Command[In, Out]) []Out {
	t.Helper()
	ctx := context.Background()
	stream := cmd.Execute(ctx, gloo.StreamOf(input...))
	results, err := stream.Collect()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return results
}

// expectStrings asserts got equals expected element-wise.
func expectStrings(t *testing.T, got []string, expected ...string) {
	t.Helper()
	if len(got) != len(expected) {
		t.Fatalf("expected %d items, got %d: %v", len(expected), len(got), got)
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Errorf("item %d: expected %q, got %q", i, expected[i], got[i])
		}
	}
}

// Source(...).To(Grep("error")).To(Sort()).To(Head(2)).Collect()
func TestComposition_FluentPipeline(t *testing.T) {
	ctx := context.Background()
	src := gloo.SliceSource([]string{
		"info: starting",
		"error: disk full",
		"error: timeout",
		"info: healthy",
		"error: auth failed",
		"error: rate limit",
	})

	result, err := gloo.ChainContext(ctx, src).
		To(Grep("error")).
		To(Sort()).
		To(Head(2)).
		Collect()
	if err != nil {
		t.Fatal(err)
	}

	items := result.([]string)
	expectStrings(t, items, "error: auth failed", "error: disk full")
}

// Compose(cmd).To(cmd).To(cmd) with pattern-built commands.
func TestComposition_Compose(t *testing.T) {
	ctx := context.Background()
	src := gloo.SliceSource([]string{
		"hello world",
		"foo bar",
		"hello earth",
	})

	cmd := gloo.Compose(Grep("hello")).
		To(ToUpper()).
		To(Sort())

	stream := gloo.From(ctx, src, cmd)
	results, err := stream.Collect()
	if err != nil {
		t.Fatal(err)
	}
	expectStrings(t, results, "HELLO EARTH", "HELLO WORLD")
}

// Commands are values — assign, pass around, compose.
func TestComposition_CommandsAsValues(t *testing.T) {
	// Build commands as values
	grep := Grep("error")
	upper := ToUpper()
	first3 := Head(3)

	// Compose them
	pipeline := gloo.Compose(grep).To(upper).To(first3)

	// Use the composed pipeline
	results := run(t, []string{
		"error: one",
		"info: two",
		"error: three",
		"error: four",
		"error: five",
	}, pipeline)
	expectStrings(t, results, "ERROR: ONE", "ERROR: THREE", "ERROR: FOUR")
}

// A stop passes through stages that have no producer of their own.
func TestComposition_StopPassesThroughPureTransforms(t *testing.T) {
	src := countUp{done: make(chan struct{})}
	double := patterns.Map(func(n int) (int, error) { return n * 2, nil })
	keepAll := patterns.Filter(func(int) (bool, error) { return true, nil })
	pipeline := gloo.Pipe(gloo.Pipe(double, keepAll), patterns.Take[int](3))

	got, err := pipeline.Execute(context.Background(), src.Stream(context.Background())).Collect()
	if err != nil || len(got) != 3 || got[0] != 0 || got[1] != 2 || got[2] != 4 {
		t.Errorf("got %v, error %v; want [0 2 4]", got, err)
	}
	waitClosed(t, src.done, "map | filter | Take(3)")
}

// cut is `cut -d<delim> -f<field>`.
func cut(delim string, field int) gloo.Command[string, string] {
	return patterns.Map(func(line string) (string, error) { return strings.Split(line, delim)[field-1], nil })
}

// replace is `sed s/from/to/`.
func replace(from, to string) gloo.Command[string, string] {
	return patterns.Map(func(line string) (string, error) { return strings.Replace(line, from, to, 1), nil })
}

// Each row is a shell pipeline that writes its output to a file.
func TestComposition_ShellPipelines(t *testing.T) {
	fs := afero.NewMemMapFs()
	for name, content := range map[string]string{
		"access.log": "10.0.0.1 GET 200\n10.0.0.2 POST 500\n10.0.0.3 GET 500",
		"error.log":  "10.0.0.2 error 500\n10.0.0.4 error 400\n",
	} {
		if err := afero.WriteFile(fs, name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lines := func(items ...string) gloo.Source[string] { return gloo.SliceSource(items) }

	tests := []struct {
		src  gloo.Source[string]
		cmd  gloo.Command[string, string]
		name string
		want string
	}{
		{
			name: "cat access.log error.log | grep 500 | cut -f1 | sort | uniq | nl",
			src:  gloo.FileSource(fs, []gloo.File{"access.log", "error.log"}),
			cmd:  gloo.Compose(Grep("500")).To(cut(" ", 1)).To(Sort()).To(Uniq()).To(Nl()),
			want: "1\t10.0.0.2\n2\t10.0.0.3\n",
		},
		{
			name: "grep WARN | sed s/WARN/WARNING/ | tr a-z A-Z | head -2",
			src:  lines("INFO: good", "WARN: disk", "WARN: memory", "WARN: cpu"),
			cmd:  gloo.Compose(Grep("WARN")).To(replace("WARN", "WARNING")).To(ToUpper()).To(Head(2)),
			want: "WARNING: DISK\nWARNING: MEMORY\n",
		},
		{
			name: "sort | uniq | tac",
			src:  lines("c", "a", "b", "a", "c"),
			cmd:  gloo.Compose(Sort()).To(Uniq()).To(Tac()),
			want: "c\nb\na\n",
		},
		{
			name: "tail -3 | cut -d, -f2 | sort",
			src:  lines("id,name", "1,alice", "4,dave", "3,charlie", "2,bob"),
			cmd:  gloo.Compose(Tail(3)).To(cut(",", 2)).To(Sort()),
			want: "bob\ncharlie\ndave\n",
		},
		{
			name: "a pipeline as a stage",
			src:  lines("foo qux", "foo baz"),
			cmd:  gloo.Compose[string](gloo.Compose(replace("foo", "bar")).To(ToUpper())).To(Sort()),
			want: "BAR BAZ\nBAR QUX\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			count, err := gloo.Into(context.Background(), tt.src, tt.cmd, gloo.WriteTo(&out))
			if err != nil || out.String() != tt.want || count != strings.Count(tt.want, "\n") {
				t.Errorf("wrote %q, count %d, error %v; want %q", out.String(), count, err, tt.want)
			}
		})
	}
}

// A stage with its own state gives nothing for an empty input.
func TestComposition_EmptyInput(t *testing.T) {
	for name, cmd := range map[string]gloo.Command[string, string]{
		"StatefulMap": Nl(), "StatefulFilter": Head(5), "Expand": Words(),
	} {
		t.Run(name, func(t *testing.T) { expectStrings(t, run(t, []string{}, cmd)) })
	}
}

const (
	errItem     gloo.Error = "item failed"
	errUpstream gloo.Error = "upstream failed"
)

// passing returns item, or errItem for "bad".
func passing(item string) (string, error) {
	if item == "bad" {
		return "not sent", errItem
	}
	return item, nil
}

// The patterns that work item by item, each as a command that passes its items.
func perItemCommands() map[string]gloo.Command[string, string] {
	batch := func(item string) ([]string, error) {
		out, err := passing(item)
		return []string{out}, err
	}
	return map[string]gloo.Command[string, string]{
		"Map":         patterns.Map(passing),
		"StatefulMap": patterns.StatefulMap(func() func(string) (string, error) { return passing }),
		"Tap": patterns.Tap(func(item string) error {
			_, err := passing(item)
			return err
		}),
		"Filter": patterns.Filter(func(item string) (bool, error) {
			_, err := passing(item)
			return true, err
		}),
		"FilterMap": patterns.FilterMap(func(item string) (string, bool, error) {
			out, err := passing(item)
			return out, true, err
		}),
		"Expand": patterns.Expand(batch),
		"Scan": patterns.Scan(func() (func(string) ([]string, error), func() ([]string, error)) {
			return batch, func() ([]string, error) { return nil, nil }
		}),
	}
}

// Given an input with an item that fails and an error of the upstream,
// when a pattern works item by item,
// then each error takes the place of its item, and the items after it follow.
func TestPerItemPatternsContinueAfterAnError(t *testing.T) {
	input := []rill.Try[string]{{Value: "a"}, {Value: "bad"}, {Value: "b"}, {Error: errUpstream}, {Value: "c"}}
	want := []rill.Try[string]{{Value: "a"}, {Error: errItem}, {Value: "b"}, {Error: errUpstream}, {Value: "c"}}
	for name, cmd := range perItemCommands() {
		t.Run(name, func(t *testing.T) {
			items := make(chan rill.Try[string], len(input))
			for _, item := range input {
				items <- item
			}
			close(items)
			var got []rill.Try[string]
			for item := range cmd.Execute(t.Context(), gloo.Wrap(items)).Chan() {
				got = append(got, item)
			}
			if !slices.EqualFunc(got, want, sameItem) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func sameItem(got, want rill.Try[string]) bool {
	return got.Value == want.Value && errors.Is(got.Error, want.Error)
}

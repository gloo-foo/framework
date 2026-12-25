package patterns_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/destel/rill"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

const errStep gloo.Error = "step failed"

// outcome is all that a consumer sees of a stream: the values, then the errors.
type outcome[T comparable] struct {
	values []T
	errs   []error
}

func observe[In any, Out comparable](cmd gloo.Command[In, Out], in gloo.Stream[In]) outcome[Out] {
	var seen outcome[Out]
	for item := range cmd.Execute(context.Background(), in).Chan() {
		if item.Error != nil {
			seen.errs = append(seen.errs, item.Error)
			continue
		}
		seen.values = append(seen.values, item.Value)
	}
	return seen
}

func (o outcome[T]) check(t *testing.T, values []T, errs ...error) {
	t.Helper()
	if errors.Is(errors.Join(o.errs...), patterns.ErrDone) {
		t.Error("ErrDone reached the output")
	}
	if !slices.Equal(o.values, values) {
		t.Errorf("values = %v, want %v", o.values, values)
	}
	if !slices.EqualFunc(o.errs, errs, errors.Is) {
		t.Errorf("errors = %v, want %v", o.errs, errs)
	}
}

// doubled emits each item twice, and ends with end on the third item.
func doubled(end error) gloo.Command[int, int] {
	return patterns.Until(func() func(int) ([]int, error) {
		seen := 0
		return func(v int) ([]int, error) {
			seen++
			if seen == 3 {
				return []int{v}, end
			}
			return []int{v, v}, nil
		}
	})
}

func TestUntil(t *testing.T) {
	for _, tt := range []struct {
		end    error
		name   string
		input  []int
		values []int
		errs   []error
	}{
		{name: "U1 the outputs keep the order", end: nil, input: []int{1, 2, 3, 4}, values: []int{1, 1, 2, 2, 3, 4, 4}},
		{name: "U1 no input", values: nil},
		{name: "U2 ErrDone keeps its outputs", end: patterns.ErrDone, input: []int{1, 2, 3, 4}, values: []int{1, 1, 2, 2, 3}},
		{
			name: "U2 a wrapped ErrDone", end: patterns.ErrDone.With(nil, "line", 3),
			input: []int{1, 2, 3, 4}, values: []int{1, 1, 2, 2, 3},
		},
		{
			name: "U3 an error of the step", end: errStep,
			input: []int{1, 2, 3, 4}, values: []int{1, 1, 2, 2}, errs: []error{errStep},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cmd := doubled(tt.end)
			observe(cmd, gloo.StreamOf(tt.input...)).check(t, tt.values, tt.errs...)
			// U5: a second run starts with fresh state.
			observe(cmd, gloo.StreamOf(tt.input...)).check(t, tt.values, tt.errs...)
		})
	}
}

func TestUntilStopsAtAnUpstreamError(t *testing.T) {
	errUpstream := errors.New("upstream broke")
	observe(doubled(patterns.ErrDone), errStream([]int{1, 2}, errUpstream)).check(t, []int{1, 1, 2, 2}, errUpstream)
}

// U2 for an input that sends its last needed item and then nothing: the output
// ends, although the upstream has not.
func TestUntilDoesNotWaitForAnotherItem(t *testing.T) {
	for name, cmd := range map[string]gloo.Command[int, int]{
		"Until": doubled(patterns.ErrDone),
		"Take":  patterns.Take[int](3),
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			silent := gloo.Generate(t.Context(), func(ctx context.Context, send func(int) bool, _ func(error)) {
				defer close(done)
				for v := range 3 {
					send(v)
				}
				<-ctx.Done()
			})
			observe(cmd, silent)
			waitClosed(t, done, name)
		})
	}
}

func TestUntilStopsAnEndlessUpstream(t *testing.T) {
	done := make(chan struct{})
	observe(doubled(patterns.ErrDone), countUp{done: done}.Stream(t.Context())).check(t, []int{0, 0, 1, 1, 2})
	waitClosed(t, done, "Until")
}

// The consumer stops between two outputs of one item.
func TestUntilStopsWithItsConsumer(t *testing.T) {
	done := make(chan struct{})
	endless := patterns.Until(func() func(int) ([]int, error) {
		return func(v int) ([]int, error) { return []int{v, v}, nil }
	})
	observe(gloo.Pipe(endless, patterns.Take[int](3)), countUp{done: done}.Stream(t.Context())).check(t, []int{0, 0, 1})
	waitClosed(t, done, "Until | Take(3)")
}

// U4 for an upstream that ignores the stop: a channel that is already full.
func TestUntilGivesTheStepNoItemAfterItsConsumerStops(t *testing.T) {
	const items = 10_000
	full := make(chan rill.Try[int], items)
	for v := range items {
		full <- rill.Try[int]{Value: v}
	}
	close(full)
	steps := 0
	counted := patterns.Until(func() func(int) ([]int, error) {
		return func(v int) ([]int, error) {
			steps++
			return []int{v}, nil
		}
	})
	out := counted.Execute(t.Context(), gloo.Wrap(full))
	<-out.Chan()
	out.Discard()
	if steps > items/2 {
		t.Errorf("the step ran %d times for one item read", steps)
	}
}

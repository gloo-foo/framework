package gloo_test

import (
	"context"
	"errors"
	"testing"

	gloo "github.com/gloo-foo/framework"
)

// Stream has the name of the framework's type and is not that type.
type Stream[T any] struct{ item T }

type namesakeSource struct{}

func (namesakeSource) Stream(context.Context) Stream[int] { return Stream[int]{item: 1} }

// siblingSource returns another type of the framework's package.
type siblingSource struct{}

func (siblingSource) Stream(context.Context) gloo.ExitStatus { return 1 }

// Given a source whose Stream method returns only the name, or only the package,
// of a stream,
// when a chain ends,
// then it reports that this is no source, and does not panic.
func TestChainNeedsTheStreamOfTheFramework(t *testing.T) {
	t.Parallel()

	for name, source := range map[string]any{
		"the name in another package": namesakeSource{},
		"another type of the package": siblingSource{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := gloo.Chain(source).Collect(); !errors.Is(err, gloo.ErrNotSource) {
				t.Errorf("got %v, want %v", err, gloo.ErrNotSource)
			}
		})
	}
}

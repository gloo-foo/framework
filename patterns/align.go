package patterns

import (
	"context"

	"github.com/destel/rill"

	gloo "github.com/gloo-foo/framework"
)

// ErrOrder reports an input of [Align] that is not sorted.
const ErrOrder gloo.Error = "patterns: the input is not in sorted order"

// Compare orders two values: the result is negative if a sorts before b, zero
// if they are equal, and positive if a sorts after b.
type Compare[T any] func(a, b T) int

// Pair is one step of [Align]: two equal items, or one item without a partner.
// An item that is not there has the zero value.
type Pair[T any] struct {
	Left, Right       T
	HasLeft, HasRight bool
}

// Align walks two sorted inputs side by side: the input of the command, which
// is the left one, and right.
//
//   - G1: Equal items are pairs, the first with the first and so on. Each other
//     item is alone. The output is in the sorted order of the inputs.
//   - G2: After the first item without a partner, an item that sorts before the
//     item ahead of it in its input is not output. ErrOrder takes its place and
//     ends the output. Two inputs in the same other order are thus accepted
//     while each item has a partner.
//   - G3: The first error of an input ends the output.
//   - G4: When the output ends, both inputs stop.
//   - G5: Memory does not depend on the length of the inputs.
//
// Shell equivalents: comm, join
func Align[T any](compare Compare[T], right gloo.Source[T]) gloo.Command[T, Pair[T]] {
	return gloo.FuncCommand[T, Pair[T]](func(ctx context.Context, left gloo.Stream[T]) gloo.Stream[Pair[T]] {
		return gloo.GenerateFrom(ctx, left, func(ctx context.Context, send func(Pair[T]) bool, sendErr func(error)) {
			other := right.Stream(ctx)
			defer other.Discard()
			a := alignment[T]{compare: compare, left: newCursor(left, compare), right: newCursor(other, compare)}
			if err := a.run(send); err != nil {
				sendErr(err)
			}
		})
	})
}

// alignment is the state of one walk. It is a value: after returns the next one.
type alignment[T any] struct {
	compare     Compare[T]
	left, right cursor[T]
	hasUnpaired bool
}

// run sends each pair, and returns the error that ends the walk.
func (a alignment[T]) run(send func(Pair[T]) bool) error {
	for {
		pair := a.pair()
		if err := a.failure(pair); err != nil {
			return err
		}
		if !pair.HasLeft && !pair.HasRight || !send(pair) {
			return nil
		}
		a = a.after(pair)
	}
}

// pair returns the pair at the heads of the inputs. It is empty at the end of
// both.
func (a alignment[T]) pair() Pair[T] {
	order := a.order()
	pair := Pair[T]{HasLeft: a.left.isLoaded && order <= 0, HasRight: order >= 0}
	if pair.HasLeft {
		pair.Left = a.left.head
	}
	if pair.HasRight {
		pair.Right = a.right.head
	}
	return pair
}

// order compares the heads. An input that has ended sorts last. If both have
// ended, the left one sorts first.
func (a alignment[T]) order() int {
	switch {
	case !a.right.isLoaded:
		return -1
	case !a.left.isLoaded:
		return 1
	default:
		return a.compare(a.left.head, a.right.head)
	}
}

// failure returns the error of an input, or ErrOrder if pair is out of order.
func (a alignment[T]) failure(pair Pair[T]) error {
	isLate := pair.HasLeft && a.left.isLate || pair.HasRight && a.right.isLate
	switch {
	case a.left.err != nil:
		return a.left.err
	case a.right.err != nil:
		return a.right.err
	case isLate && a.isUnpaired(pair):
		return ErrOrder
	default:
		return nil
	}
}

// isUnpaired reports whether pair, or a pair before it, is one item.
func (a alignment[T]) isUnpaired(pair Pair[T]) bool {
	return a.hasUnpaired || pair.HasLeft != pair.HasRight
}

// after returns the alignment with the items of pair used.
func (a alignment[T]) after(pair Pair[T]) alignment[T] {
	a.hasUnpaired = a.isUnpaired(pair)
	if pair.HasLeft {
		a.left = a.left.next(a.compare)
	}
	if pair.HasRight {
		a.right = a.right.next(a.compare)
	}
	return a
}

// cursor reads one input item by item. It is a value: next returns the next one.
type cursor[T any] struct {
	items    <-chan rill.Try[T]
	err      error
	head     T
	isLoaded bool // the input has not ended, so head is an item of it
	isLate   bool // head sorts before the item ahead of it
}

// newCursor returns a cursor at the first item of an input.
func newCursor[T any](input gloo.Stream[T], compare Compare[T]) cursor[T] {
	return cursor[T]{items: input.Chan()}.next(compare)
}

// next returns the cursor at the item after head.
func (c cursor[T]) next(compare Compare[T]) cursor[T] {
	item, isOpen := <-c.items
	if !isOpen || item.Error != nil {
		return cursor[T]{items: c.items, err: item.Error}
	}
	return cursor[T]{
		items:    c.items,
		head:     item.Value,
		isLoaded: true,
		isLate:   c.isLoaded && compare(c.head, item.Value) > 0,
	}
}

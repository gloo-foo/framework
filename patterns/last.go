package patterns

import (
	gloo "github.com/gloo-foo/framework"
)

// Size is a measure of stream items: the limit of [LastSize], or what one item
// adds to it.
type Size int

// Last emits the last n items — the shell `tail -n N`.
//
//   - L1: The output is the last n items in their order, or each item when the
//     input is shorter.
//   - L2: With n <= 0 the output is empty, and the upstream stops at once.
//   - L3: An error of the upstream is the only output.
//   - L4: Memory depends on n, not on the length of the input.
func Last[T any](n Count) gloo.Command[T, T] {
	return LastSize(Size(n), func(T) Size { return 1 })
}

// LastSize emits the shortest run of last items whose measures add up to limit
// or more — the lines that `tail -c N` needs. Each item adds measure(item),
// which is at least 1.
//
//   - L5: The output is that run in its order, or each item when all of them
//     together measure less.
//   - L2, L3 and L4 hold for limit as for n.
func LastSize[T any](limit Size, measure func(T) Size) gloo.Command[T, T] {
	if limit <= 0 {
		return Take[T](0)
	}
	return produce(func(in gloo.Stream[T], send func(T) bool, sendErr func(error)) {
		kept := suffix[T]{limit: limit, measure: measure}
		keep := func(item T) ([]T, error) {
			kept = kept.add(item)
			return nil, nil
		}
		if err := until(in, keep, send); err != nil {
			sendErr(err)
			return
		}
		sendAll(kept.items, send)
	})
}

// suffix is the shortest run of last items that reaches limit. It is a value:
// add returns the next one.
type suffix[T any] struct {
	measure func(T) Size
	items   []T
	limit   Size
	total   Size
}

// add appends item, and drops each first item that the limit no longer needs.
func (s suffix[T]) add(item T) suffix[T] {
	s.items = append(s.items, item)
	s.total += s.measure(item)
	for {
		first := s.measure(s.items[0])
		if s.total-first < s.limit {
			return s
		}
		s.total -= first
		s.items = s.items[1:]
	}
}

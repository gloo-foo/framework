package patterns

import (
	gloo "github.com/gloo-foo/framework"
)

// Take emits the first n items of its input and then stops the upstream — the
// framework equivalent of `head -n` exiting and killing its feeders via
// SIGPIPE.
//
// This is the early-termination primitive that StatefulFilter cannot express:
// a filter may drop items but can never declare "I need nothing more", so a
// filter-based head over an infinite or huge source reads everything. Take
// actively tears the upstream down, so `Take(3)` over an infinite source
// terminates instantly and leaks no goroutines, and `FileSource | Take(3)`
// reads only a small prefix of the file.
//
// Stages DOWNSTREAM of Take run to completion normally: `Take(3)` composed
// before a sort still yields three sorted lines, exactly as
// `seq inf | head -3 | sort` does. Take is the building block for head,
// grep -m, sed q, and any user-defined early exit.
//
// Take stops at the FIRST upstream error: the error is forwarded and nothing
// after it is emitted — unlike the per-item transforms (Map, Filter, Expand,
// Tap), which continue past error items. An early exit that kept reading a
// broken input would defeat its purpose.
//
// n <= 0 emits nothing and stops the upstream immediately.
func Take[T any](n Count) gloo.Command[T, T] {
	if n <= 0 {
		return produce(func(gloo.Stream[T], func(T) bool, func(error)) {})
	}
	return Until(func() func(T) ([]T, error) {
		var seen Count
		return func(item T) ([]T, error) {
			seen++
			if seen == n {
				return []T{item}, ErrDone
			}
			return []T{item}, nil
		}
	})
}

// Count is the number of items a prefix pattern (Take, Head, Drop) emits or
// skips — the N of `head -n N`.
type Count int

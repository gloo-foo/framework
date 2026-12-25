package patterns

import (
	gloo "github.com/gloo-foo/framework"
)

// Reduce creates a Command that folds its input into one value, and keeps only
// that value in memory.
//
//   - R1: The output is one item: initial, with step applied to it for each input
//     item in order.
//   - R2: Without input, the output is initial.
//   - R3: An error of the upstream is the only output.
//
// This is the pattern for a summary that grows item by item. Use Aggregate when
// the summary needs all items at once.
//
// Shell equivalents: wc, grep -c
//
// Example — counting lines:
//
//	patterns.Reduce(0, func(count int, _ string) int { return count + 1 })
func Reduce[In, Out any](initial Out, step func(Out, In) Out) gloo.Command[In, Out] {
	return produce(func(in gloo.Stream[In], send func(Out) bool, sendErr func(error)) {
		result := initial
		add := func(item In) ([]Out, error) {
			result = step(result, item)
			return nil, nil
		}
		if err := until(in, add, send); err != nil {
			sendErr(err)
			return
		}
		send(result)
	})
}

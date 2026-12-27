package patterns

import (
	"context"

	gloo "github.com/gloo-foo/framework"
)

// produce builds a Command whose output is produced by a cancellation-aware
// body over the input stream, hiding the FuncCommand + Generate plumbing. Stop
// propagates to the input via in.Stop, so a downstream stop tears the whole
// chain down (the SIGPIPE analogue).
func produce[In, Out any](
	body func(in gloo.Stream[In], send func(Out) bool, sendErr func(error)),
) gloo.Command[In, Out] {
	return gloo.FuncCommand[In, Out](func(ctx context.Context, in gloo.Stream[In]) gloo.Stream[Out] {
		return gloo.GenerateFrom(ctx, in, func(_ context.Context, send func(Out) bool, sendErr func(error)) {
			body(in, send, sendErr)
		})
	})
}

// collectInput drains the whole input into a slice, reporting any stream error.
// The bool reports whether collection succeeded. It collects via Stream.Collect,
// which on the first error DISCARDS the upstream (stop + drain) — the SIGPIPE
// analogue — so an erroring upstream that would keep producing is stopped, not
// merely abandoned.
func collectInput[In any](in gloo.Stream[In], sendErr func(error)) ([]In, bool) {
	items, err := in.Collect()
	if err != nil {
		sendErr(err)
		return nil, false
	}
	return items, true
}

// eachValue drives every input item through step, and reports whether the
// downstream still reads at the end of the input.
//
//   - An error does not end the stream, whether it is an item of the input or
//     the result of step: a shell filter goes on after it wrote an error line.
//     The error takes the place of the item.
//   - step returns false once the downstream has stopped. The loop then ends, and
//     produce's teardown discards the rest.
func eachValue[In any](in gloo.Stream[In], sendErr func(error), step func(In) (bool, error)) bool {
	for item := range in.Chan() {
		isReading, err := true, item.Error
		if err == nil {
			isReading, err = step(item.Value)
		}
		if err != nil {
			sendErr(err)
			continue
		}
		if !isReading {
			return false
		}
	}
	return true
}

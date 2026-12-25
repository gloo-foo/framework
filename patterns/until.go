package patterns

import (
	"errors"

	gloo "github.com/gloo-foo/framework"
)

// ErrDone is what the step of [Until] returns with its last outputs. It is a
// signal, not a failure, so it does not reach the output stream.
const ErrDone gloo.Error = "patterns: no more input is needed"

// Until creates a Command that decides, item by item, when it has seen enough.
// The factory returns a step with its own state, and the step returns the
// outputs of one item.
//
//   - U1: The outputs of each item follow in the order of the items.
//   - U2: With ErrDone, the outputs returned with it are the last ones. The
//     upstream stops, and the command does not wait for another item.
//   - U3: The first error of the upstream, or the first other error of the
//     step, ends the output after the outputs before it.
//   - U4: When the consumer stops, the step gets no more items.
//   - U5: Each Execute calls the factory once, so the command is reusable.
//
// This is the pattern for a command that exits early.
//
// Shell equivalents: head, grep -m, sed q
//
// Example — building sed /re/q, which prints up to the first match:
//
//	func Quit(re *regexp.Regexp) gloo.Command[string, string] {
//	    return patterns.Until(func() func(string) ([]string, error) {
//	        return func(line string) ([]string, error) {
//	            if re.MatchString(line) {
//	                return []string{line}, patterns.ErrDone
//	            }
//	            return []string{line}, nil
//	        }
//	    })
//	}
func Until[In, Out any](factory func() func(In) ([]Out, error)) gloo.Command[In, Out] {
	return produce(func(in gloo.Stream[In], send func(Out) bool, sendErr func(error)) {
		if err := until(in, factory(), send); err != nil && !errors.Is(err, ErrDone) {
			sendErr(err)
		}
	})
}

// until runs step over the input. It returns the error of the input or of the
// step, or ErrDone when the step or the consumer needs nothing more.
func until[In, Out any](in gloo.Stream[In], step func(In) ([]Out, error), send func(Out) bool) error {
	for item := range in.Chan() {
		if item.Error != nil {
			return item.Error
		}
		if err := advance(item.Value, step, send); err != nil {
			return err
		}
	}
	return nil
}

// advance runs step on one item and sends its outputs.
func advance[In, Out any](item In, step func(In) ([]Out, error), send func(Out) bool) error {
	outs, err := step(item)
	if err != nil && !errors.Is(err, ErrDone) {
		return err
	}
	if !sendAll(outs, send) {
		return ErrDone
	}
	return err
}

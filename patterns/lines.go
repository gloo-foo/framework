package patterns

import (
	"bytes"
	"errors"

	gloo "github.com/gloo-foo/framework"
)

// newline ends each line of a byte stream.
var newline = []byte{'\n'}

// Lines creates a Command that cuts a stream of byte chunks into lines. It is
// the end of a pipeline that works on bytes and not on lines, such as a decoder.
//
//   - N1: The output is the text of all chunks together, cut at each newline.
//     The place where one chunk ends and the next one starts has no effect.
//   - N2: The newline is not part of a line. Text after the last newline is the
//     last line.
//   - N3: The first error of the upstream ends the output, after the text
//     before it.
//   - N4: A line is sent when its newline arrives, so memory depends on the
//     longest line, not on the length of the input.
//
// Shell equivalents: base64 -d, tr '\n' ' '
func Lines() gloo.Command[[]byte, []byte] {
	return produce(func(in gloo.Stream[[]byte], send func([]byte) bool, sendErr func(error)) {
		var rest []byte
		err := until(in, func(chunk []byte) ([][]byte, error) {
			var lines [][]byte
			lines, rest = cutLines(rest, chunk)
			return lines, nil
		}, send)
		if errors.Is(err, ErrDone) {
			return
		}
		if len(rest) > 0 {
			send(rest)
		}
		if err != nil {
			sendErr(err)
		}
	})
}

// cutLines returns the lines that chunk completes, and the text after them.
// rest is the text that the chunks before it left.
func cutLines(rest, chunk []byte) (lines [][]byte, after []byte) {
	parts := bytes.Split(chunk, newline)
	parts[0] = append(rest, parts[0]...)
	last := len(parts) - 1
	return parts[:last], bytes.Clone(parts[last])
}

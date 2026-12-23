package patterns

import (
	"io"

	"github.com/destel/rill"

	gloo "github.com/gloo-foo/framework"
)

// feedStdin writes each input item to the child's stdin, newline-terminated.
// Each line is written immediately (no user-space buffering) so a streaming
// child sees input as it arrives; the kernel pipe buffer provides batching.
// Write failures are not reported — they mean the child stopped reading (e.g.
// head -1 exiting), which a shell silences via SIGPIPE. Once writing stops —
// the child is gone, or the upstream errored — the input is DISCARDED (stopped
// and drained, the SIGPIPE analogue), so even an unbounded upstream terminates
// as `yes | head -1` does in a shell. The first upstream error, if
// any, is returned.
func feedStdin(in gloo.Stream[[]byte], stdin io.WriteCloser) error {
	defer func() { _ = stdin.Close() }()
	f := stdinFeeder{stdin: stdin, isWriting: true}
	for item := range in.Chan() {
		f = f.feed(item)
		if !f.isWriting {
			in.Discard()
			break
		}
	}
	return f.inErr
}

// stdinFeeder carries the per-line state of feedStdin. It is an immutable
// value: each step returns the updated feeder.
type stdinFeeder struct {
	stdin     io.WriteCloser
	inErr     error
	line      []byte
	isWriting bool
}

// feed handles one stream item: an upstream error stops writing; a value is
// written. The caller stops feeding (and discards the input) as soon as
// isWriting drops, so feed gets no item after writing stopped.
func (f stdinFeeder) feed(item rill.Try[[]byte]) stdinFeeder {
	if item.Error != nil {
		return f.recordErr(item.Error)
	}
	return f.write(item.Value)
}

// recordErr records the first upstream error and stops further writes; the
// caller then discards the remaining input.
func (f stdinFeeder) recordErr(err error) stdinFeeder {
	if f.inErr == nil {
		f.inErr = err
	}
	f.isWriting = false
	return f
}

// write sends one newline-terminated line, disabling further writes if the
// child has stopped reading.
func (f stdinFeeder) write(value []byte) stdinFeeder {
	f.line = append(f.line[:0], value...)
	f.line = append(f.line, '\n')
	if _, err := f.stdin.Write(f.line); err != nil {
		f.isWriting = false
	}
	return f
}

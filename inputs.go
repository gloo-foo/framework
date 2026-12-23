package gloo

import (
	"context"
	"io"

	"github.com/spf13/afero"
)

// useInput reads one input, reporting false once the consumer has stopped.
type useInput func(io.Reader) bool

// await returns the result of call, or false when ctx ends first. The call then
// goes on in its goroutine, and late receives its result. It does not start a call
// after the end (S4).
func await[T any](ctx context.Context, call func() T, late func(T)) (T, bool) {
	var none T
	if ctx.Err() != nil {
		return none, false
	}
	results := make(chan T, 1)
	go func() { results <- call() }()
	select {
	case result := <-results:
		return result, true
	case <-ctx.Done():
		go func() { late(<-results) }()

		return none, false
	}
}

// awaitedReader reads r until ctx ends, and is then at its end. A blocked read keeps
// buf, so p stays free for the caller.
type awaitedReader struct {
	ctx context.Context
	r   io.Reader
	buf []byte
}

// readResult is what one Read returned.
type readResult struct {
	err error
	n   int
}

func newAwaitedReader(ctx context.Context, r io.Reader, size ChunkSize) awaitedReader {
	return awaitedReader{ctx: ctx, r: r, buf: make([]byte, size)}
}

func (a awaitedReader) Read(p []byte) (int, error) {
	read := func() readResult {
		n, err := a.r.Read(a.buf[:min(len(p), len(a.buf))])

		return readResult{n: n, err: err}
	}
	result, isRead := await(a.ctx, read, func(readResult) {})
	if !isRead {
		return 0, io.EOF
	}

	return copy(p, a.buf[:result.n]), result.err
}

// openResult is what one Open returned.
type openResult struct {
	file afero.File
	err  error
}

// closeLate closes a file that opened after the end (S5). Nobody waits for it, so
// nobody can receive its error.
func closeLate(opened openResult) {
	if opened.err == nil {
		_ = opened.file.Close()
	}
}

// eachFile opens and uses each file in turn. A file that does not open is reported,
// and the next one follows.
func eachFile(ctx context.Context, fs afero.Fs, files []File, use useInput, sendErr func(error)) {
	for _, file := range files {
		opened, isOpen := await(ctx, func() openResult {
			f, err := fs.Open(string(file))

			return openResult{file: f, err: err}
		}, closeLate)
		if !isOpen {
			return
		}
		if opened.err != nil {
			sendErr(opened.err)

			continue
		}
		if !useAndClose(ctx, opened.file, use, sendErr) {
			return
		}
	}
}

// eachReader uses each reader in turn.
func eachReader(ctx context.Context, readers []io.Reader, use useInput, sendErr func(error)) {
	for _, r := range readers {
		if !useAndClose(ctx, r, use, sendErr) {
			return
		}
	}
}

// useAndClose uses r, and closes it if it is a Closer (S3). It reports whether the
// next input follows.
func useAndClose(ctx context.Context, r io.Reader, use useInput, sendErr func(error)) bool {
	isReading := use(r)
	if c, ok := r.(io.Closer); ok {
		reportClose(ctx, c, sendErr)
	}

	return isReading && ctx.Err() == nil
}

// reportClose closes c. After the end of ctx the cause is the error of the stream
// (S1), so a failure to close is not.
func reportClose(ctx context.Context, c io.Closer, sendErr func(error)) {
	if err := c.Close(); err != nil && ctx.Err() == nil {
		sendErr(err)
	}
}

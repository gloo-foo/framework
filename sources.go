package gloo

import (
	"bufio"
	"bytes"
	"context"
	"io"

	"github.com/spf13/afero"
)

// File is the path of a file. It has its own type so that a path is not a text.
type File string

// MaxLineSize bounds how large a single input line may grow (1 GiB).
// bufio.Scanner's default 64KB token limit would abort pipelines on long
// lines (minified JSON, JSONL, long log lines), where shell tools like cat,
// grep, and sed handle arbitrary line lengths. The buffer grows on demand,
// so the cap costs no memory for typical input.
const MaxLineSize = 1 << 30

// initialScanBufferSize is the starting scan buffer; it grows as needed up
// to MaxLineSize.
const initialScanBufferSize = 64 * 1024

// newline is the terminator of a line.
const newline Terminator = '\n'

// scanFunc extracts the current scanner token as a value of type T.
type scanFunc[T any] func(*bufio.Scanner) T

// NewLineScanner returns a line scanner that handles lines up to MaxLineSize,
// matching shell line-tool semantics. Command authors reading lines from an
// io.Reader directly should use this instead of bufio.NewScanner to avoid
// the default 64KB line-length limit. A line is the text before a newline, and a
// carriage return is part of it. It returns a value; take its address
// once (or store it in a variable) and scan from there — do not copy it after
// the first Scan call.
func NewLineScanner(r io.Reader) bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, initialScanBufferSize), MaxLineSize)
	s.Split(scanTerminated(newline))
	return *s
}

// scanTerminated returns a bufio.SplitFunc splitting records at the given
// terminator byte, emitting a final unterminated record — bufio.ScanLines
// semantics generalized to any terminator (NUL for -z/-0 input). Unlike
// ScanLines it performs no carriage-return stripping: records pass verbatim.
func scanTerminated(t Terminator) bufio.SplitFunc {
	return func(data []byte, isEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, byte(t)); i >= 0 {
			return i + 1, data[:i], nil
		}
		if isEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	}
}

// scanText extracts the current token as a string (copies from scan buffer).
func scanText(s *bufio.Scanner) string { return s.Text() }

// scanBytes extracts the current token as a []byte copy.
// bufio.Scanner.Bytes() returns a slice sharing the scan buffer, so we must copy.
func scanBytes(s *bufio.Scanner) []byte {
	return append([]byte(nil), s.Bytes()...)
}

// scanAll scans every record from r, sending each scanned value. It returns false the instant send reports the
// consumer has stopped, so callers stop early.
func scanAll[T any](r io.Reader, split bufio.SplitFunc, scan scanFunc[T], send func(T) bool, sendErr func(error)) bool {
	scanner := NewLineScanner(r)
	scanner.Split(split)
	for scanner.Scan() {
		if !send(scan(&scanner)) {
			return false
		}
	}
	if err := scanner.Err(); err != nil {
		sendErr(err)
	}
	return true
}

// scanInput returns the use of one input by a line source.
func scanInput[T any](
	ctx context.Context,
	split bufio.SplitFunc,
	scan scanFunc[T],
	send func(T) bool,
	sendErr func(error),
) useInput {
	return func(r io.Reader) bool {
		return scanAll(newAwaitedReader(ctx, r, initialScanBufferSize), split, scan, send, sendErr)
	}
}

// SliceSource creates a Source from an in-memory slice.
// This is the equivalent of shell here-strings or echo piping.
func SliceSource[T any](items []T) Source[T] {
	return sliceSource[T]{items: items}
}

// sliceSource streams an in-memory slice. Value receiver — immutable, reusable.
type sliceSource[T any] struct {
	items []T
}

func (s sliceSource[T]) Stream(ctx context.Context) Stream[T] {
	// Generate (not StreamOf) so the source is cancellation-aware: a downstream
	// Take or a cancelled context stops emission instead of pushing the whole
	// slice into the pipe.
	return Generate(ctx, func(_ context.Context, send func(T) bool, _ func(error)) {
		for _, item := range s.items {
			if !send(item) {
				return
			}
		}
	})
}

// FileSource creates a stream of string lines from files on the given filesystem.
// A line is the text before a newline, and a carriage return is part of it.
// [ReaderSource] says how it ends.
func FileSource(fs afero.Fs, files []File) Source[string] {
	return FileSourceTerminated(fs, files, newline)
}

// ByteFileSource creates a stream of []byte lines from files on the given filesystem.
// Each line is an independent copy, safe to retain after the next scan.
func ByteFileSource(fs afero.Fs, files []File) Source[[]byte] {
	return ByteFileSourceTerminated(fs, files, newline)
}

// FileSourceTerminated is FileSource splitting records at an explicit
// terminator instead of newlines — pass NUL for -z/-0 style input.
func FileSourceTerminated(fs afero.Fs, files []File, t Terminator) Source[string] {
	return typedFileSource[string]{fs: fs, files: files, scan: scanText, split: scanTerminated(t)}
}

// ByteFileSourceTerminated is ByteFileSource splitting records at an explicit
// terminator — pass NUL for -z/-0 style input.
func ByteFileSourceTerminated(fs afero.Fs, files []File, t Terminator) Source[[]byte] {
	return typedFileSource[[]byte]{fs: fs, files: files, scan: scanBytes, split: scanTerminated(t)}
}

// typedFileSource streams files record-by-record. Value receiver — immutable,
// reusable.
type typedFileSource[T any] struct {
	fs    afero.Fs
	scan  scanFunc[T]
	split bufio.SplitFunc
	files []File
}

func (s typedFileSource[T]) Stream(ctx context.Context) Stream[T] {
	return Generate(ctx, func(pctx context.Context, send func(T) bool, sendErr func(error)) {
		eachFile(pctx, s.fs, s.files, scanInput(pctx, s.split, s.scan, send, sendErr), sendErr)
	})
}

// ReaderSource creates a stream of string lines from readers. A line is the text
// before a newline, and a carriage return is part of it.
//
// Each file and reader source of this package ends in the same way:
//
//   - S1: When ctx ends, the stream ends with the cause of ctx, unless it already
//     gave an error. A read or an open that is blocked does not delay the end.
//   - S2: When the consumer stops, the stream ends without an error. A read or an
//     open that is blocked does not delay the end.
//   - S3: The source closes a file, and a reader that is an [io.Closer], when it
//     stops with it. It does not wait for a blocked read, so Close ends the read of
//     a pipe or a connection.
//   - S4: After the end the source sends nothing, so the start of a line does not
//     pass for a line. It starts no read and no open.
//   - S5: An open that is blocked at the end closes its file when it returns.
//
// The read of a terminal does not end with Close. It takes the next input, which is
// then lost.
func ReaderSource(readers []io.Reader) Source[string] {
	return ReaderSourceTerminated(readers, newline)
}

// ByteReaderSource creates a stream of []byte lines from readers.
// Each line is an independent copy, safe to retain after the next scan.
func ByteReaderSource(readers []io.Reader) Source[[]byte] {
	return ByteReaderSourceTerminated(readers, newline)
}

// ReaderSourceTerminated is ReaderSource splitting records at an explicit
// terminator instead of newlines — pass NUL for -z/-0 style input.
func ReaderSourceTerminated(readers []io.Reader, t Terminator) Source[string] {
	return typedReaderSource[string]{readers: readers, scan: scanText, split: scanTerminated(t)}
}

// ByteReaderSourceTerminated is ByteReaderSource splitting records at an
// explicit terminator — pass NUL for -z/-0 style input.
func ByteReaderSourceTerminated(readers []io.Reader, t Terminator) Source[[]byte] {
	return typedReaderSource[[]byte]{readers: readers, scan: scanBytes, split: scanTerminated(t)}
}

// typedReaderSource streams readers record-by-record. Value receiver —
// immutable, reusable.
type typedReaderSource[T any] struct {
	scan    scanFunc[T]
	split   bufio.SplitFunc
	readers []io.Reader
}

func (s typedReaderSource[T]) Stream(ctx context.Context) Stream[T] {
	return Generate(ctx, func(pctx context.Context, send func(T) bool, sendErr func(error)) {
		eachReader(pctx, s.readers, scanInput(pctx, s.split, s.scan, send, sendErr), sendErr)
	})
}

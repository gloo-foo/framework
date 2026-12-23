package gloo_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/afero"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

const (
	// errEnd is the cause with which a test ends a context.
	errEnd gloo.Error = "the end of the test context"
	// errClose is the failure of an input to close.
	errClose gloo.Error = "the close of the test input"
)

// within fails the test if wait does not return in time.
func within(t *testing.T, what string, wait func()) {
	t.Helper()

	done := make(chan struct{})
	go func() { defer close(done); wait() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not happen within 2 seconds", what)
	}
}

// signal is an event that happens once.
type signal struct {
	c    chan struct{}
	once *sync.Once
}

func newSignal() signal { return signal{c: make(chan struct{}), once: new(sync.Once)} }

func (s signal) fire() { s.once.Do(func() { close(s.c) }) }

func (s signal) wait() { <-s.c }

func (s signal) hasFired() bool {
	select {
	case <-s.c:
		return true
	default:
		return false
	}
}

// blocked is an input that gives the text "a\nb" and then blocks until release. Its Close
// does not end a read, as for a terminal, and fails. That failure is not the reason
// for the end, so a test does not expect it.
type blocked struct {
	afero.File
	text    *strings.Reader
	reached signal
	release signal
	closed  signal
	next    signal
	used    signal
}

func newBlocked(t *testing.T) blocked {
	t.Helper()

	in := blocked{
		text:    strings.NewReader("a\nb"),
		reached: newSignal(),
		release: newSignal(),
		closed:  newSignal(),
		next:    newSignal(),
		used:    newSignal(),
	}
	t.Cleanup(in.release.fire)

	return in
}

func (b blocked) Read(p []byte) (int, error) {
	b.used.fire()
	if b.text.Len() > 0 {
		return b.text.Read(p)
	}
	b.reached.fire()
	b.release.wait()

	return 0, io.EOF
}

func (b blocked) Close() error { b.closed.fire(); return errClose }

// firstFile is the name of the blocked file of a blockedFs.
const firstFile = "first"

// blockedFs opens in at any name, and records the open of another file than the
// first. When isOpenBlocked is set, the open blocks until
// release.
type blockedFs struct {
	afero.Fs
	in            blocked
	isOpenBlocked bool
}

func (f blockedFs) Open(name string) (afero.File, error) {
	if name != firstFile {
		f.in.next.fire()
	}
	f.in.used.fire()
	if f.isOpenBlocked {
		f.in.reached.fire()
		f.in.release.wait()
	}

	return f.in, nil
}

// following is the input after a blocked one. It records that a source used it.
type following struct{ used signal }

func (f following) Read([]byte) (int, error) { f.used.fire(); return 0, io.EOF }

func (f following) Close() error { f.used.fire(); return nil }

// result is the complete content of a stream.
type result struct {
	items []string
	errs  []error
}

// running is a stream of a source under test, with the type of its items erased.
type running struct {
	read    func() result
	discard func()
}

// start is a source that is ready to run on an input.
type start func(context.Context) running

func starting[T string | []byte](source gloo.Source[T]) start {
	return func(ctx context.Context) running {
		stream := source.Stream(ctx)

		return running{discard: stream.Discard, read: func() result {
			var got result
			for item := range stream.Chan() {
				if item.Error != nil {
					got.errs = append(got.errs, item.Error)
					continue
				}
				got.items = append(got.items, string(item.Value))
			}

			return got
		}}
	}
}

// sourceKind is one source of the package.
type sourceKind struct {
	open func(in blocked, isOpenBlocked bool) start
	name string
	// read is what the source makes of the text "a\nb" before the end.
	read []string
}

func readerKinds() []sourceKind {
	inputs := func(in blocked) []io.Reader { return []io.Reader{in, following{in.next}} }

	return []sourceKind{
		{name: "lines_of_reader", read: []string{"a"}, open: func(in blocked, _ bool) start {
			return starting(gloo.ReaderSource(inputs(in)))
		}},
		{name: "byte_lines_of_reader", read: []string{"a"}, open: func(in blocked, _ bool) start {
			return starting(gloo.ByteReaderSourceTerminated(inputs(in), gloo.NewLine))
		}},
		{name: "chunks_of_reader", read: []string{"a\nb"}, open: func(in blocked, _ bool) start {
			return starting(gloo.ChunkReaderSource(inputs(in), 0))
		}},
	}
}

func fileKinds() []sourceKind {
	files := []gloo.File{firstFile, "second"}

	return []sourceKind{
		{name: "lines_of_file", read: []string{"a"}, open: func(in blocked, isOpenBlocked bool) start {
			return starting(gloo.FileSource(blockedFs{in: in, isOpenBlocked: isOpenBlocked}, files))
		}},
		{name: "chunks_of_file", read: []string{"a\nb"}, open: func(in blocked, isOpenBlocked bool) start {
			return starting(gloo.ChunkFileSource(blockedFs{in: in, isOpenBlocked: isOpenBlocked}, files, 0))
		}},
	}
}

func sameErrors(got, want []error) bool {
	return slices.EqualFunc(got, want, errors.Is)
}

func TestSourceEndsDuringARead(t *testing.T) {
	t.Parallel()

	for _, kind := range append(readerKinds(), fileKinds()...) {
		t.Run("S1_S3_S4/context_ends/"+kind.name, func(t *testing.T) {
			t.Parallel()

			in := newBlocked(t)
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			stream := kind.open(in, false)(ctx)
			within(t, "the blocked read", in.reached.wait)

			cancel(errEnd)

			var got result
			within(t, "the end of the stream", func() { got = stream.read() })
			if !slices.Equal(got.items, kind.read) || !sameErrors(got.errs, []error{errEnd}) {
				t.Errorf("stream = %q %v, want %q [%v]", got.items, got.errs, kind.read, errEnd)
			}
			within(t, "the close of the input", in.closed.wait)
			if in.next.hasFired() {
				t.Error("the source went to the next input after the end")
			}
		})
		t.Run("S2_S3/consumer_stops/"+kind.name, func(t *testing.T) {
			t.Parallel()

			in := newBlocked(t)
			stream := kind.open(in, false)(context.Background())
			within(t, "the blocked read", in.reached.wait)

			within(t, "the end of the stream", stream.discard)
			within(t, "the close of the input", in.closed.wait)
			if in.next.hasFired() {
				t.Error("the source went to the next input after the end")
			}
		})
	}
}

func TestSourceEndsDuringAnOpen(t *testing.T) {
	t.Parallel()

	for _, kind := range fileKinds() {
		t.Run("S1_S5/context_ends/"+kind.name, func(t *testing.T) {
			t.Parallel()

			in := newBlocked(t)
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			stream := kind.open(in, true)(ctx)
			within(t, "the blocked open", in.reached.wait)

			cancel(errEnd)

			var got result
			within(t, "the end of the stream", func() { got = stream.read() })
			if len(got.items) != 0 || !sameErrors(got.errs, []error{errEnd}) {
				t.Errorf("stream = %q %v, want [] [%v]", got.items, got.errs, errEnd)
			}
			in.release.fire()
			within(t, "the close of the late file", in.closed.wait)
			if in.next.hasFired() {
				t.Error("the source went to the next input after the end")
			}
		})
		t.Run("S2_S5/consumer_stops/"+kind.name, func(t *testing.T) {
			t.Parallel()

			in := newBlocked(t)
			stream := kind.open(in, true)(context.Background())
			within(t, "the blocked open", in.reached.wait)

			within(t, "the end of the stream", stream.discard)
			in.release.fire()
			within(t, "the close of the late file", in.closed.wait)
			if in.next.hasFired() {
				t.Error("the source went to the next input after the end")
			}
		})
	}
}

func TestSourceStartsAfterTheEnd(t *testing.T) {
	t.Parallel()

	for _, kind := range append(readerKinds(), fileKinds()...) {
		t.Run("S1_S4/"+kind.name, func(t *testing.T) {
			t.Parallel()

			in := newBlocked(t)
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errEnd)

			var got result
			within(t, "the end of the stream", func() { got = kind.open(in, false)(ctx).read() })

			if len(got.items) != 0 || !sameErrors(got.errs, []error{errEnd}) {
				t.Errorf("stream = %q %v, want [] [%v]", got.items, got.errs, errEnd)
			}
			select {
			case <-in.used.c:
				t.Error("the source used its input after the end")
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

// pipe is the read end of a pipe that signals its second read. A pipeline that read
// one line is then blocked, or about to block, in that read.
type pipe struct {
	*io.PipeReader
	reads  *atomic.Int32
	second signal
}

func newPipe() (pipe, *io.PipeWriter) {
	r, w := io.Pipe()

	return pipe{PipeReader: r, reads: new(atomic.Int32), second: newSignal()}, w
}

func (p pipe) Read(b []byte) (int, error) {
	if p.reads.Add(1) == 2 {
		p.second.fire()
	}

	return p.PipeReader.Read(b)
}

// TestPipelineEndsDuringARead runs whole pipelines over a pipe, whose read ends when
// the source closes it (S3).
func TestPipelineEndsDuringARead(t *testing.T) {
	t.Parallel()

	upper := patterns.Map(func(line string) (string, error) { return strings.ToUpper(line), nil })

	t.Run("S1/context_ends", func(t *testing.T) {
		t.Parallel()

		stdin, typed := newPipe()
		ctx, cancel := context.WithCancelCause(context.Background())
		var out strings.Builder
		var err error
		go func() {
			_, _ = io.WriteString(typed, "a\n")
			stdin.second.wait()
			cancel(errEnd)
		}()

		within(t, "the end of the pipeline", func() { _, err = gloo.Pump(ctx, upper, stdin, &out) })

		if !errors.Is(err, errEnd) {
			t.Errorf("Pump error = %v, want %v", err, errEnd)
		}
		if _, err := io.WriteString(typed, "b\n"); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("a write after the end = %v, want %v", err, io.ErrClosedPipe)
		}
	})
	t.Run("S2/head_has_its_lines", func(t *testing.T) {
		t.Parallel()

		stdin, typed := newPipe()
		var out strings.Builder
		var err error
		go func() { _, _ = io.WriteString(typed, "a\nb\n") }()

		within(t, "the end of the pipeline", func() {
			_, err = gloo.Pump(context.Background(), patterns.Take[string](1), stdin, &out)
		})

		if err != nil || out.String() != "a\n" {
			t.Errorf("Pump = %q %v, want %q <nil>", out.String(), err, "a\n")
		}
	})
}

// TestGenerateSendAfterTheEnd pins S6. A producer that sends after the end picks
// between two ready channels, so one send alone could pass by chance.
func TestGenerateSendAfterTheEnd(t *testing.T) {
	t.Parallel()

	const sends = 32
	ctx, cancel := context.WithCancelCause(context.Background())
	accepted := 0
	stream := gloo.Generate(ctx, func(_ context.Context, send func(int) bool, _ func(error)) {
		cancel(errEnd)
		for i := range sends {
			if send(i) {
				accepted++
			}
		}
	})

	var values int
	var errs []error
	for item := range stream.Chan() {
		if item.Error != nil {
			errs = append(errs, item.Error)
			continue
		}
		values++
	}
	if accepted != 0 || values != 0 || !sameErrors(errs, []error{errEnd}) {
		t.Errorf("S6: accepted %d, emitted %d, errors %v; want 0, 0, [%v]", accepted, values, errs, errEnd)
	}
}

// slowly gives its text in reads of at most size bytes.
type slowly struct {
	text *strings.Reader
	size int
}

func (s slowly) Read(p []byte) (int, error) { return s.text.Read(p[:min(len(p), s.size)]) }

// FuzzReaderSourceContent checks that the way a source reads does not change its
// content: chunks join to the input, and records are the input split at NUL.
func FuzzReaderSourceContent(f *testing.F) {
	f.Add("", uint8(1))
	f.Add("a\x00b", uint8(1))
	f.Add("a\x00\x00b\x00", uint8(2))
	f.Add("no terminator", uint8(255))
	f.Add(strings.Repeat("a line longer than the buffer of the source", 2_000)+"\x00b", uint8(255))
	f.Fuzz(func(t *testing.T, text string, size uint8) {
		inputs := func() []io.Reader {
			return []io.Reader{slowly{text: strings.NewReader(text), size: int(size) + 1}}
		}

		chunks := starting(gloo.ChunkReaderSource(inputs(), 3))(context.Background()).read()
		if got := strings.Join(chunks.items, ""); got != text || chunks.errs != nil {
			t.Errorf("chunks = %q %v, want %q", got, chunks.errs, text)
		}

		want := strings.Split(text, "\x00")
		if want[len(want)-1] == "" {
			want = want[:len(want)-1]
		}
		records := starting(gloo.ReaderSourceTerminated(inputs(), 0))(context.Background()).read()
		if !slices.Equal(records.items, want) || records.errs != nil {
			t.Errorf("records = %q %v, want %q", records.items, records.errs, want)
		}
	})
}

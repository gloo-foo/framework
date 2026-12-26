package patterns

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	gloo "github.com/gloo-foo/framework"
)

// sigtermGracePeriod is how long a cancelled child process gets to exit after
// SIGTERM before it is forcibly killed.
const sigtermGracePeriod = 10 * time.Second

// Errors emitted by Subprocess. Each wraps the underlying cause and the process
// name, so callers can match with errors.Is(err, ErrSubprocessStart) etc.
const (
	ErrSubprocessStdinPipe  gloo.Error = "subprocess: stdin pipe"
	ErrSubprocessStdoutPipe gloo.Error = "subprocess: stdout pipe"
	ErrSubprocessStart      gloo.Error = "subprocess: start"
	ErrSubprocessReadStdout gloo.Error = "subprocess: read stdout"
	ErrSubprocess           gloo.Error = "subprocess"
)

// process is the subset of *exec.Cmd that the runner drives. The seam lets
// tests inject pipe/start failures that are otherwise unreachable.
type process interface {
	StdinPipe() (io.WriteCloser, error)
	StdoutPipe() (io.ReadCloser, error)
	Start() error
	Wait() error
}

// ProcessName is the program that a [Process] runs: a path, or a name to look up
// in PATH.
type ProcessName string

// ProcessArg is an argument of a [Process].
type ProcessArg string

// Process describes a program to run. Only the Name is required.
type Process struct {
	// Stderr gets the error output of the program. Nil is the error output of
	// this process, and io.Discard is none.
	Stderr io.Writer
	// Name is the program.
	Name ProcessName
	// Dir is the directory the program runs in. Empty is the current one.
	Dir string
	// Args is the arguments after the name.
	Args []ProcessArg
	// Env is variables, as "KEY=value", in addition to the ones of this process.
	// If a key occurs twice, the last value counts.
	Env []string
	// IsExitIgnored makes an exit status other than 0 a success.
	IsExitIgnored bool
}

// Strings returns a copy of a list with another string type, such as arguments
// of a command package as the ones of a [Process].
func Strings[To, From ~string](from []From) []To {
	out := make([]To, len(from))
	for i, item := range from {
		out[i] = To(item)
	}
	return out
}

// spawn creates a context-bound process. realSpawn is the production
// implementation; tests substitute a fake.
type spawn func(ctx context.Context, p Process) process

// realSpawn builds an *exec.Cmd configured for shell-pipe cancellation
// semantics: SIGTERM on context cancel, escalating to SIGKILL after a grace
// period.
func realSpawn(ctx context.Context, p Process) process {
	executable := string(p.Name)
	cmd := exec.CommandContext(ctx, executable, Strings[string](p.Args)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = sigtermGracePeriod
	cmd.Dir = p.Dir
	cmd.Env = append(cmd.Environ(), p.Env...)
	cmd.Stderr = p.stderr()
	return cmd
}

// stderr returns the error output for os/exec, for which nil is none.
func (p Process) stderr() io.Writer {
	switch p.Stderr {
	case nil:
		return os.Stderr
	case io.Discard:
		return nil
	default:
		return p.Stderr
	}
}

// exitError returns the error of a finished program, or nil if p ignores it.
func (p Process) exitError(err error) error {
	if _, isExit := errors.AsType[*exec.ExitError](err); isExit && p.IsExitIgnored {
		return nil
	}
	return err
}

// Subprocess creates a Command that forks an external process, streaming the
// input stream to the child's stdin while capturing the child's stdout as the
// output stream. Both directions run concurrently, exactly like a process in a
// shell pipeline: the child starts immediately and produces output while input
// is still arriving, so memory stays bounded regardless of input size.
//
// A program that does not start fails with ErrSubprocessStart, and an exit status
// other than 0 fails with ErrSubprocess, unless the Process ignores it. A downstream stop (the SIGPIPE analogue) or context cancellation
// closes the pipes and sends SIGTERM, escalating to SIGKILL after a grace
// period — so `subprocess | Take(3)` terminates the child promptly.
//
// If the child stops reading stdin early (e.g. head -1 exiting), the upstream
// is STOPPED and its remaining output discarded — so even `infinite | child`
// terminates, exactly as `yes | head -1` does — and the pipeline result is
// determined by the child's exit code, mirroring shell SIGPIPE semantics.
//
// This pattern is reserved for commands that wrap irreplaceable external tools
// (e.g., perl, git). Per constitution INV-1, subprocess usage is discouraged —
// if the algorithm can be implemented in pure Go, it must be.
//
// Example — building a Perl command:
//
//	func Perl(script PerlScript) gloo.Command[[]byte, []byte] {
//	    return patterns.Subprocess(patterns.Process{Name: "perl", Args: []patterns.ProcessArg{"-e", patterns.ProcessArg(script)}})
//	}
func Subprocess(p Process) gloo.Command[[]byte, []byte] {
	return subprocessWith(realSpawn, p)
}

// subprocessWith is Subprocess with an injectable spawn, used by tests. The
// child runs under the producer scope (pctx), so both a downstream Stop and an
// external cancellation tear it down.
func subprocessWith(sp spawn, p Process) gloo.Command[[]byte, []byte] {
	return gloo.FuncCommand[[]byte, []byte](func(ctx context.Context, in gloo.Stream[[]byte]) gloo.Stream[[]byte] {
		return gloo.GenerateFrom(ctx, in, func(pctx context.Context, send func([]byte) bool, sendErr func(error)) {
			subprocess{spawn: sp, ctx: pctx, program: p, in: in, send: send, sendErr: sendErr}.run()
		})
	})
}

// subprocess owns one execution of a child process. It is an immutable value:
// setup steps (start, openPipes) return an UPDATED copy carrying the process
// handle and pipes rather than mutating in place.
type subprocess struct {
	ctx     context.Context
	in      gloo.Stream[[]byte]
	proc    process
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	spawn   spawn
	send    func([]byte) bool
	sendErr func(error)
	program Process
}

// run starts the child and pumps data. On a setup failure it simply returns:
// GenerateFrom discards the input stream (stop + drain) once the producer
// returns, so the upstream is stopped rather than drained forever.
func (s subprocess) run() {
	started, ok := s.start()
	if !ok {
		return
	}
	started.pump()
}

// start spawns the process, opens its pipes, and launches it, returning the
// subprocess value carrying the process handle and pipes.
func (s subprocess) start() (subprocess, bool) {
	s.proc = s.spawn(s.ctx, s.program)
	piped, ok := s.openPipes()
	if !ok {
		return piped, false
	}
	return piped, piped.launch()
}

// openPipes wires the child's stdin and stdout, reporting the first failure.
func (s subprocess) openPipes() (subprocess, bool) {
	stdin, err := s.proc.StdinPipe()
	if err != nil {
		s.sendErr(ErrSubprocessStdinPipe.With(err, "process", s.program.Name))
		return s, false
	}
	stdout, err := s.proc.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		s.sendErr(ErrSubprocessStdoutPipe.With(err, "process", s.program.Name))
		return s, false
	}
	s.stdin, s.stdout = stdin, stdout
	return s, true
}

// launch starts the child, closing the pipes if it fails to start.
func (s subprocess) launch() bool {
	if err := s.proc.Start(); err != nil {
		s.closePipes()
		s.sendErr(ErrSubprocessStart.With(err, "process", s.program.Name))
		return false
	}
	return true
}

// pump feeds stdin and scans stdout concurrently, then reports any errors from
// the input stream, the scan, and the child's exit status.
func (s subprocess) pump() {
	inErrCh := make(chan error, 1)
	go func() { inErrCh <- feedStdin(s.in, s.stdin) }()
	stop := s.watchCancel()
	scanErr := s.scan()
	close(stop)
	s.report(<-inErrCh, scanErr, s.proc.Wait())
}

// watchCancel closes the pipes on context cancellation (downstream Stop or
// external cancel) so the scanner and stdin feeder unblock even when a
// grandchild keeps the pipes open. It returns a channel to close on a normal
// finish.
func (s subprocess) watchCancel() chan struct{} {
	stop := make(chan struct{})
	go func() {
		select {
		case <-s.ctx.Done():
			s.closePipes()
		case <-stop:
		}
	}()
	return stop
}

// closePipes tears down both pipe ends (best-effort).
func (s subprocess) closePipes() {
	_ = s.stdin.Close()
	_ = s.stdout.Close()
}

// scan reads stdout line by line, emitting each line. A downstream stop (send
// returns false) or a scan error closes stdout so the child dies of EPIPE
// rather than blocking on a write.
func (s subprocess) scan() error {
	scanner := gloo.NewLineScanner(s.stdout)
	for scanner.Scan() {
		if !s.send(append([]byte(nil), scanner.Bytes()...)) {
			_ = s.stdout.Close()
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		_ = s.stdout.Close()
		return err
	}
	return nil
}

// report surfaces the three possible failures. When the producer scope was
// cancelled (downstream Stop or external cancel), all fallout is teardown noise
// — Generate reports external cancellation itself — so report nothing.
func (s subprocess) report(inErr, scanErr, waitErr error) {
	if s.ctx.Err() != nil {
		return
	}
	s.reportRaw(inErr)
	s.reportWrapped(ErrSubprocessReadStdout, scanErr)
	s.reportWrapped(ErrSubprocess, s.program.exitError(waitErr))
}

// reportRaw forwards an upstream stream error unchanged.
func (s subprocess) reportRaw(err error) {
	if err != nil {
		s.sendErr(err)
	}
}

// reportWrapped forwards err wrapped in sentinel with the process name.
func (s subprocess) reportWrapped(sentinel gloo.Error, err error) {
	if err != nil {
		s.sendErr(sentinel.With(err, "process", s.program.Name))
	}
}

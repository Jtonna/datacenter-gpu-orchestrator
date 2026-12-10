package fitparams

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Timeout bounds one run of the tool; it reads metadata only and takes a
// few seconds. On timeout the process is killed and the run fails.
const Timeout = 60 * time.Second

// Output caps: stdout is a few short lines, so a run that prints more is
// garbage; stderr is kept for the failure message only.
const (
	StdoutCap = 64 << 10
	StderrCap = 4 << 10
)

// Result is one finished run: its output and how long it took.
// TextFallback: the run asked for the JSON form was refused (a tool of a
// build before it) and this is the text form's run (TextArgv).
type Result struct {
	Stdout       string
	Stderr       string // the first StderrCap bytes
	Took         time.Duration
	TextFallback bool
}

// RunError says why a run did not give usable output. Stderr is the first
// StderrCap bytes the tool printed. Exited: the tool ran and exited with a
// non-zero status (not a start failure, timeout or cancel).
type RunError struct {
	Reason string
	Stderr string
	Exited bool
}

func (e *RunError) Error() string {
	if s := firstLines(e.Stderr, 3); s != "" {
		return e.Reason + "; stderr: " + s
	}
	return e.Reason
}

// Run starts argv[0] with argv[1:] and env (the whole environment), waits at
// most timeout (Timeout when 0) and returns its output. A start failure, a
// non-zero exit, a timeout, a cancelled ctx and a stdout over StdoutCap are
// *RunError values; Parse is the caller's next step.
func Run(ctx context.Context, argv, env []string, timeout time.Duration) (Result, error) {
	if len(argv) == 0 {
		return Result{}, &RunError{Reason: "no program to run"}
	}
	if timeout <= 0 {
		timeout = Timeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second // do not hang on pipes held by stray children
	stdout := &capBuffer{max: StdoutCap}
	stderr := &capBuffer{max: StderrCap}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	start := time.Now()
	err := cmd.Run()
	res := Result{Stdout: stdout.String(), Stderr: stderr.String(), Took: time.Since(start)}
	fail := func(reason string) (Result, error) {
		return res, &RunError{Reason: reason, Stderr: res.Stderr}
	}
	exited := func(reason string) (Result, error) {
		return res, &RunError{Reason: reason, Stderr: res.Stderr, Exited: true}
	}
	switch {
	case ctx.Err() != nil:
		return fail("cancelled")
	case tctx.Err() != nil:
		return fail(fmt.Sprintf("no answer within %v", timeout))
	case err != nil:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return exited("the tool failed (" + ee.ProcessState.String() + ")")
		}
		return fail("the tool could not be started: " + err.Error())
	case stdout.over:
		return fail(fmt.Sprintf("the tool printed more than %d bytes on stdout", StdoutCap))
	}
	return res, nil
}

// capBuffer keeps at most max bytes (the first ones) and notes an overflow.
type capBuffer struct {
	b    bytes.Buffer
	max  int
	over bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	room := c.max - c.b.Len()
	if len(p) > room {
		c.over = true
		if room > 0 {
			c.b.Write(p[:room])
		}
		return len(p), nil
	}
	c.b.Write(p)
	return len(p), nil
}

func (c *capBuffer) String() string { return c.b.String() }

// RefusedJSON: err is a run asked for the JSON form that the tool refused
// as a build before it does: it exited non-zero and printed nothing on
// stdout. Any failure of that shape qualifies (the refusal's wording is the
// argument parser's); the text form's run then says whether the tool works.
func RefusedJSON(argv []string, res Result, err error) bool {
	re, ok := err.(*RunError)
	if !ok || !re.Exited || strings.TrimSpace(res.Stdout) != "" {
		return false
	}
	_, asks := TextArgv(argv)
	return asks
}

// firstLines is the first n non-empty lines of s joined with " | ".
// firstLines is the first n non-empty lines of s, the tool's own "error"
// lines first: its reason ("error: invalid argument: ...") can follow a
// device library's start-up noise.
func firstLines(s string, n int) string {
	var errs, rest []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "error") {
			errs = append(errs, line)
		} else {
			rest = append(rest, line)
		}
	}
	keep := append(errs, rest...)
	if len(keep) > n {
		keep = keep[:n]
	}
	return strings.Join(keep, " | ")
}

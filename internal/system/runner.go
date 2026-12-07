package system

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Cmd is one command for a Runner.
type Cmd struct {
	Name string
	Args []string
	// Root runs the command as root: through `sudo -n` when jboot isn't root.
	Root  bool
	Env   []string // extra KEY=VALUE pairs
	Stdin io.Reader
	Dir   string
}

// Output is what a command printed.
type Output struct {
	Stdout string
	Stderr string
}

// Exec runs commands. Steps depend on this interface so tests can fake it.
type Exec interface {
	Run(ctx context.Context, c Cmd) (Output, error)
}

// Runner runs real commands, writing every command and all its output to Log.
type Runner struct {
	Log io.Writer
	// UseSudo prefixes Root commands with `sudo -n`. False when jboot is root.
	UseSudo bool
	mu      sync.Mutex
}

// CommandError is returned when a command exits non-zero. Its message ends
// with the last lines of stderr so the cause shows up without opening the log.
type CommandError struct {
	Cmd    string
	Err    error
	Stderr string
}

func (e *CommandError) Error() string {
	msg := fmt.Sprintf("%s: %v", e.Cmd, e.Err)
	if tail := lastLines(e.Stderr, 3); tail != "" {
		msg += ": " + tail
	}
	return msg
}

func (e *CommandError) Unwrap() error { return e.Err }

// Run runs c, waits for it and logs it. A non-zero exit is a *CommandError;
// if ctx was cancelled, that error wraps ctx.Err().
func (r *Runner) Run(ctx context.Context, c Cmd) (Output, error) {
	name, args, extraEnv := r.command(c)
	env := append(os.Environ(), extraEnv...)

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Dir = c.Dir
	cmd.Stdin = c.Stdin
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	line := strings.TrimSpace(strings.Join(append([]string{name}, args...), " "))
	start := time.Now()
	err := cmd.Run()

	r.mu.Lock()
	if r.Log != nil {
		fmt.Fprintf(r.Log, "\n$ %s\n", line)
		writeLine(r.Log, stdout.Bytes())
		writeLine(r.Log, stderr.Bytes())
		status := "ok"
		if err != nil {
			status = err.Error()
		}
		fmt.Fprintf(r.Log, "# %s (%s)\n", status, time.Since(start).Round(time.Millisecond))
	}
	r.mu.Unlock()

	out := Output{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out, &CommandError{Cmd: shortCmd(c), Err: err, Stderr: out.Stderr}
	}
	return out, nil
}

// command returns what actually runs for c: the program, its arguments and the
// variables to add to jboot's environment.
func (r *Runner) command(c Cmd) (name string, args, env []string) {
	if !c.Root || !r.UseSudo {
		return c.Name, c.Args, c.Env
	}
	// sudo resets the environment, so extra variables go through `env`.
	args = []string{"-n"}
	if len(c.Env) > 0 {
		args = append(append(args, "env"), c.Env...)
	}
	args = append(append(args, c.Name), c.Args...)
	return "sudo", args, nil
}

// writeLine writes b to w, ending it with a newline if it has none.
func writeLine(w io.Writer, b []byte) {
	if len(b) == 0 {
		return
	}
	w.Write(b)
	if b[len(b)-1] != '\n' {
		io.WriteString(w, "\n")
	}
}

func shortCmd(c Cmd) string {
	s := c.Name
	if len(c.Args) > 0 {
		s += " " + c.Args[0]
	}
	return s
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, " | "))
}

// OpenLog creates ~/.cache/jboot/run-<timestamp>.log.
func OpenLog(home string, now time.Time) (*os.File, error) {
	dir := filepath.Join(home, ".cache", "jboot")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "run-"+now.Format("20060102-150405")+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

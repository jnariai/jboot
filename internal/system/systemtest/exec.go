// Package systemtest provides a fake system.Exec for tests of code that runs
// commands, such as Steps.
package systemtest

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/jnariai/jboot/internal/system"
)

// Result is a scripted command result. A non-empty Err makes Run return a
// *system.CommandError carrying Stderr, as a real non-zero exit would.
type Result struct {
	Stdout string
	Stderr string
	Err    string
}

// Exec is a fake system.Exec. It records every command and answers with the
// Result of the longest matching prefix (see On; ties go to the latest); unmatched commands succeed
// with no output. The zero value is ready to use and safe for concurrent use.
type Exec struct {
	mu    sync.Mutex
	cmds  []system.Cmd
	rules []rule
}

type rule struct {
	prefix string
	fn     func(system.Cmd) Result
}

// On scripts the Result for commands whose Line starts with prefix, matched
// on whole words: "apt-get install" matches "apt-get install -y git" but not
// "apt-get installx". A prefix starting with "root: " matches only root
// commands; any other prefix matches both.
func (e *Exec) On(prefix string, r Result) *Exec {
	return e.OnFunc(prefix, func(system.Cmd) Result { return r })
}

// OnFunc is On with a computed Result, for commands whose answer depends on
// earlier commands (e.g. dpkg-query after apt-get install).
func (e *Exec) OnFunc(prefix string, fn func(system.Cmd) Result) *Exec {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rules = append(e.rules, rule{prefix: prefix, fn: fn})
	return e
}

// Run implements system.Exec.
func (e *Exec) Run(ctx context.Context, c system.Cmd) (system.Output, error) {
	if err := ctx.Err(); err != nil {
		return system.Output{}, err
	}
	line := Line(c)
	e.mu.Lock()
	e.cmds = append(e.cmds, c)
	var match *rule
	for i := range e.rules {
		r := &e.rules[i]
		if matches(line, r.prefix) && (match == nil || len(r.prefix) >= len(match.prefix)) {
			match = r
		}
	}
	e.mu.Unlock()
	if match == nil {
		return system.Output{}, nil
	}
	res := match.fn(c)
	out := system.Output{Stdout: res.Stdout, Stderr: res.Stderr}
	if res.Err != "" {
		return out, &system.CommandError{Cmd: line, Err: errors.New(res.Err), Stderr: res.Stderr}
	}
	return out, nil
}

// Cmds returns the commands run so far, in order.
func (e *Exec) Cmds() []system.Cmd {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]system.Cmd(nil), e.cmds...)
}

// Lines returns the Line of every command run so far, in order.
func (e *Exec) Lines() []string {
	var lines []string
	for _, c := range e.Cmds() {
		lines = append(lines, Line(c))
	}
	return lines
}

// Count returns how many commands run so far match prefix, as in On.
func (e *Exec) Count(prefix string) int {
	n := 0
	for _, l := range e.Lines() {
		if matches(l, prefix) {
			n++
		}
	}
	return n
}

const rootMarker = "root: "

// Line renders c as "name arg…", prefixed with "root: " when c.Root is set,
// so tests can tell root commands apart: "root: apt-get update".
func Line(c system.Cmd) string {
	s := strings.Join(append([]string{c.Name}, c.Args...), " ")
	if c.Root {
		s = rootMarker + s
	}
	return s
}

// matches reports whether line starts with prefix on a word boundary. A prefix
// without the "root: " marker matches commands whether or not they run as root.
func matches(line, prefix string) bool {
	if !strings.HasPrefix(prefix, rootMarker) {
		line = strings.TrimPrefix(line, rootMarker)
	}
	return line == prefix || strings.HasPrefix(line, prefix+" ")
}

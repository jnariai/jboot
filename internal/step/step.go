// Package step is jboot's domain core: what a Step is, how a Selection is
// resolved from Requires, and how a Selection is executed into a Summary.
// Vocabulary follows CONTEXT.md.
package step

import "context"

// Step is one self-contained unit of setup that brings the machine to a
// desired state.
type Step interface {
	Info() Info
	// Run brings the machine to the Step's desired state. It must be
	// idempotent and must honour env.DryRun. It returns Done, AlreadyDone or
	// Failed; Skipped is decided by the executor, never by a Step.
	Run(ctx context.Context, env Env) Report
}

// Info describes a Step without running it.
type Info struct {
	ID          string
	Title       string
	Description string
	// Group is the heading the Step is listed under in the checklist, e.g.
	// "Docker". Steps of a Group sit together in the registry.
	Group string
	// Requires lists the IDs of Steps that must succeed before this one.
	Requires []string
	// Hidden Steps (the Base Step) are never shown in the checklist and are
	// always part of every Selection.
	Hidden  bool
	Options []Option
}

// Option is a Step Option: a per-Step setting with a default, set by
// answering a question or by a flag.
type Option struct {
	Key      string // unique within the Step, e.g. "chsh"
	Question string
	Kind     OptionKind
	Default  string // "true"/"false" for KindBool
	Flag     string // CLI flag that sets it, e.g. "--zsh-no-chsh"
	// Required string Options must not be left empty when asked about.
	Required bool
}

type OptionKind int

const (
	KindBool OptionKind = iota + 1
	KindString
)

// Env is what a Step receives for one Run.
type Env struct {
	DryRun bool
	// Options holds this Step's Option values by Key.
	Options map[string]string
	// Stage reports a short progress line for the running Step, e.g.
	// "cloning zsh-autosuggestions". Never nil.
	Stage func(msg string)
}

// Outcome is how a Step ended in a Run.
type Outcome int

const (
	Done Outcome = iota + 1
	AlreadyDone
	Failed
	Skipped
)

func (o Outcome) String() string {
	switch o {
	case Done:
		return "done"
	case AlreadyDone:
		return "already done"
	case Failed:
		return "failed"
	case Skipped:
		return "skipped"
	}
	return "unknown"
}

// succeeded reports whether Steps that Require this one may run.
func (o Outcome) succeeded() bool { return o == Done || o == AlreadyDone }

// Report is what a Step returns from Run.
type Report struct {
	Outcome   Outcome
	Warnings  []string
	FollowUps []string
	// Detail is a short explanation shown on the Summary line, e.g. why a
	// Step Failed or was Skipped.
	Detail string
	// Notes are informational lines shown under the Step in the Summary,
	// e.g. the SSH public key to copy.
	Notes []string
}

// Result pairs a Step with its Report, for the Summary.
type Result struct {
	Info   Info
	Report Report
}

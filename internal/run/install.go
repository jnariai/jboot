package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/steps"
	"github.com/jnariai/jboot/internal/system"
)

// Exit codes.
const (
	ExitOK        = 0
	ExitFailed    = 1
	ExitUsage     = 2
	ExitCancelled = 130
)

// Machine is what a Run needs from the outside world. Tests replace it.
type Machine struct {
	Detect func() (system.Facts, error)
	// Exec returns the command runner, writing command output to log.
	Exec        func(log io.Writer, useSudo bool) system.Exec
	AcquireSudo func(context.Context) error
	// Steps returns the registry bound to sys.
	Steps func(sys *system.System) []step.Step
	Now   func() time.Time
}

// RealMachine is the Machine jboot runs on.
func RealMachine() Machine {
	return Machine{
		Detect: system.Detect,
		Exec: func(log io.Writer, useSudo bool) system.Exec {
			return &system.Runner{Log: log, UseSudo: useSudo}
		},
		AcquireSudo: system.AcquireSudo,
		Steps:       steps.All,
		Now:         time.Now,
	}
}

// Config is one Run's choices from the command line.
type Config struct {
	// IDs are the chosen Step IDs (before Requires are added). With a UI and
	// no IDs, the UI's checklist chooses them.
	IDs    []string
	DryRun bool
	// Options holds the Step Option values set by flags (Args.Options).
	Options map[string]map[string]string
	Color   bool
	Version string
	Stdout  io.Writer
	Stderr  io.Writer
	// SummaryJSON, when not empty, is where the Summary is also written as
	// JSON (the hidden --summary-json flag; see SummaryJSON).
	SummaryJSON string
	// UI is the interactive interface. nil means plain mode:
	// no questions, plain progress lines and the plain Summary.
	UI Interface
}

// ErrCancelled is what an Interface returns when the user cancels (Ctrl-C,
// or Esc in a form). The Run then exits 130.
var ErrCancelled = errors.New("cancelled")

// Interface is the interactive interface, implemented by internal/ui. Install
// calls it in the order of the interactive flow; every method may return
// ErrCancelled.
type Interface interface {
	// Precheck runs check (a dry run of every visible Step) while showing
	// that the machine is being checked, and returns its Summary.
	Precheck(ctx context.Context, check func(context.Context) step.Summary) (step.Summary, error)
	// Checklist lets the user choose Steps and returns their IDs.
	Checklist(ctx context.Context, items []ChecklistItem) ([]string, error)
	// Ask asks every question, prefilled with its Value, and returns the
	// answers by Step ID and Option Key.
	Ask(ctx context.Context, questions []Question) (map[string]map[string]string, error)
	// Progress runs execute, showing one line per Step of the Selection,
	// and returns its Summary. A cancelled Run still returns the Summary,
	// along with ErrCancelled.
	Progress(ctx context.Context, sel []step.Info, execute func(context.Context, step.Hooks) step.Summary) (step.Summary, error)
	// Summary writes the Summary for the user.
	Summary(w io.Writer, sum step.Summary, logPath string)
}

// ChecklistItem is one visible Step in the checklist.
type ChecklistItem struct {
	Info step.Info
	// AlreadySetUp says the pre-check found the Step Already Done.
	AlreadySetUp bool
}

// Question is one Step Option to ask about.
type Question struct {
	StepID    string
	StepTitle string
	Option    step.Option
	// Value is the prefilled answer: the Option's default.
	Value string
}

// defaulter is a Step whose Option defaults depend on the machine (the SSH
// Step reads git config). They prefill the questions.
type defaulter interface {
	Defaults(ctx context.Context) map[string]string
}

// Install runs the lifecycle: Detect → Preflight → [pre-check →
// checklist] → Resolve → Step Option values [→ questions] → log → temp dir →
// sudo → Execute → Summary. The bracketed parts happen only with a UI. It
// returns the exit code. Cancelling ctx (Ctrl-C) stops the running Step,
// Skips the rest, still prints the Summary and returns ExitCancelled.
func Install(ctx context.Context, m Machine, c Config) int {
	facts, err := m.Detect()
	if err != nil {
		fmt.Fprintln(c.Stderr, "jboot:", err)
		return ExitFailed
	}
	warnings, err := system.Preflight(facts)
	for _, w := range warnings {
		fmt.Fprintln(c.Stderr, "warning:", w)
	}
	if err != nil {
		fmt.Fprintln(c.Stderr, "jboot:", err)
		return ExitFailed
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the sudo keep-alive
	cancelled := func(err error) bool { return errors.Is(err, ErrCancelled) || ctx.Err() != nil }

	tmp, err := os.MkdirTemp("", "jboot-")
	if err != nil {
		fmt.Fprintln(c.Stderr, "jboot: can't create a temp directory:", err)
		return ExitFailed
	}
	defer os.RemoveAll(tmp)
	// The Steps hold this pointer. Until the log is open, commands (the
	// pre-check and the Option defaults) write their output nowhere.
	sys := system.New(facts, m.Exec(io.Discard, !facts.Root), tmp)
	registry := m.Steps(sys)

	ids := c.IDs
	var pre *precheck
	if c.UI != nil && len(ids) == 0 {
		pre, err = runPrecheck(ctx, c, registry)
		if err == nil {
			ids, err = c.UI.Checklist(ctx, pre.items)
		}
		if cancelled(err) {
			return ExitCancelled
		} else if err != nil {
			fmt.Fprintln(c.Stderr, "jboot:", err)
			return ExitFailed
		}
		if len(ids) == 0 {
			fmt.Fprintln(c.Stdout, "Nothing ticked, so there's nothing to do.")
			return ExitOK
		}
	}

	sel, err := step.Resolve(registry, ids)
	var unknown step.UnknownStepError
	if errors.As(err, &unknown) {
		fmt.Fprintf(c.Stderr, "unknown step %q; see `jboot list`\n", unknown.ID)
		return ExitUsage
	} else if err != nil {
		fmt.Fprintln(c.Stderr, "internal error:", err)
		return ExitFailed
	}
	for _, n := range addedNotes(sel) {
		fmt.Fprintln(c.Stdout, "note:", n)
	}
	options := optionValues(ctx, sel.Steps, c.Options)
	if c.UI != nil {
		if qs := questions(sel.Steps, c.Options, options); len(qs) > 0 {
			answers, err := c.UI.Ask(ctx, qs)
			if cancelled(err) {
				return ExitCancelled
			} else if err != nil {
				fmt.Fprintln(c.Stderr, "jboot:", err)
				return ExitFailed
			}
			for id, vals := range answers {
				for k, v := range vals {
					options[id][k] = v
				}
			}
		}
	}

	// A dry run changes nothing on disk, so it writes no log.
	log := &lockedWriter{w: io.Discard}
	logPath := ""
	if !c.DryRun {
		f, err := system.OpenLog(facts.Home, m.Now())
		if err != nil {
			fmt.Fprintln(c.Stderr, "jboot: can't create the log:", err)
			return ExitFailed
		}
		defer f.Close()
		log.w, logPath = f, f.Name()
		fmt.Fprintf(log, "jboot %s, %s\n%s %s (%s), arch %s, WSL %t, systemd %t, container %t, root %t\n",
			c.Version, m.Now().Format(time.RFC3339), facts.OSID, facts.VersionID, facts.PrettyName,
			facts.Arch, facts.WSL, facts.Systemd, facts.Container, facts.Root)
	}
	sys.Exec = m.Exec(log, !facts.Root)

	if !facts.Root && !c.DryRun && !pre.allAlreadyDone(sel, options) {
		if err := m.AcquireSudo(ctx); err != nil {
			if ctx.Err() != nil {
				return ExitCancelled
			}
			fmt.Fprintln(c.Stderr, "jboot: sudo:", err)
			return ExitFailed
		}
	}

	logHooks := step.Hooks{
		Started: func(i step.Info) { fmt.Fprintf(log, "==> %s\n", i.Title) },
		Stage:   func(_ step.Info, msg string) { fmt.Fprintf(log, "    %s\n", msg) },
	}
	execute := func(ctx context.Context, h step.Hooks) step.Summary {
		return step.Execute(ctx, sel, c.DryRun, options, teeHooks(logHooks, h))
	}
	shown := tildePath(logPath, facts.Home)
	var sum step.Summary
	var runErr error
	if c.UI != nil {
		infos := make([]step.Info, len(sel.Steps))
		for i, s := range sel.Steps {
			infos[i] = s.Info()
		}
		sum, runErr = c.UI.Progress(ctx, infos, execute)
		if runErr != nil && !cancelled(runErr) {
			fmt.Fprintln(c.Stderr, "jboot:", runErr)
		}
		c.UI.Summary(c.Stdout, sum, shown)
	} else {
		sum = execute(ctx, step.Hooks{
			Started: func(i step.Info) { fmt.Fprintf(c.Stdout, "==> %s\n", i.Title) },
			Stage:   func(_ step.Info, msg string) { fmt.Fprintf(c.Stdout, "    %s\n", msg) },
		})
		PrintSummary(c.Stdout, sum, shown, c.Color)
	}
	PrintSummary(log, sum, shown, false)

	code := ExitOK
	switch {
	case cancelled(runErr):
		code = ExitCancelled
	case sum.AnyFailed():
		code = ExitFailed
	}
	if c.SummaryJSON != "" {
		if err := writeSummaryJSON(c.SummaryJSON, NewSummaryJSON(sum, c.DryRun, code)); err != nil {
			fmt.Fprintln(c.Stderr, "jboot: can't write the Summary as JSON:", err)
			if code == ExitOK {
				code = ExitFailed
			}
		}
	}
	return code
}

// teeHooks calls both a's and b's hooks.
func teeHooks(a, b step.Hooks) step.Hooks {
	return step.Hooks{
		Started: func(i step.Info) {
			call1(a.Started, i)
			call1(b.Started, i)
		},
		Stage: func(i step.Info, msg string) {
			if a.Stage != nil {
				a.Stage(i, msg)
			}
			if b.Stage != nil {
				b.Stage(i, msg)
			}
		},
		Finished: func(r step.Result) {
			call1(a.Finished, r)
			call1(b.Finished, r)
		},
	}
}

func call1[T any](f func(T), v T) {
	if f != nil {
		f(v)
	}
}

// optionValues returns the Step Option values for steps: defaults (the
// machine's, from a defaulter, over the static ones), replaced by flags.
func optionValues(ctx context.Context, steps []step.Step, fromFlags map[string]map[string]string) map[string]map[string]string {
	infos := make([]step.Info, len(steps))
	for i, s := range steps {
		infos[i] = s.Info()
	}
	vals := OptionValues(infos, nil)
	for i, s := range steps {
		d, ok := s.(defaulter)
		if !ok || len(infos[i].Options) == 0 {
			continue
		}
		for k, v := range d.Defaults(ctx) {
			if _, known := vals[infos[i].ID][k]; known && v != "" {
				vals[infos[i].ID][k] = v
			}
		}
	}
	for id, flagVals := range fromFlags {
		for k, v := range flagVals {
			if _, known := vals[id][k]; known {
				vals[id][k] = v
			}
		}
	}
	return vals
}

// questions lists the Step Options of steps not set by a flag, in Selection
// order, prefilled from values.
func questions(steps []step.Step, fromFlags, values map[string]map[string]string) []Question {
	var qs []Question
	for _, s := range steps {
		info := s.Info()
		for _, o := range info.Options {
			if _, set := fromFlags[info.ID][o.Key]; set {
				continue
			}
			qs = append(qs, Question{StepID: info.ID, StepTitle: info.Title, Option: o, Value: values[info.ID][o.Key]})
		}
	}
	return qs
}

// precheck is the dry run of every visible Step behind the checklist.
type precheck struct {
	items    []ChecklistItem
	outcomes map[string]step.Outcome
	options  map[string]map[string]string
}

func runPrecheck(ctx context.Context, c Config, registry []step.Step) (*precheck, error) {
	var visible []string
	for _, s := range registry {
		if info := s.Info(); !info.Hidden {
			visible = append(visible, info.ID)
		}
	}
	sel, err := step.Resolve(registry, visible)
	if err != nil {
		return nil, err
	}
	pre := &precheck{outcomes: map[string]step.Outcome{}}
	sum, err := c.UI.Precheck(ctx, func(ctx context.Context) step.Summary {
		pre.options = optionValues(ctx, sel.Steps, c.Options)
		return step.Execute(ctx, sel, true, pre.options, step.Hooks{})
	})
	if err != nil {
		return nil, err
	}
	for _, r := range sum.Results {
		pre.outcomes[r.Info.ID] = r.Report.Outcome
	}
	for _, s := range registry {
		if info := s.Info(); !info.Hidden {
			pre.items = append(pre.items, ChecklistItem{Info: info, AlreadySetUp: pre.outcomes[info.ID] == step.AlreadyDone})
		}
	}
	return pre, nil
}

// allAlreadyDone reports whether the pre-check found every Step of sel
// Already Done with the same Option values, so the Run needs no sudo.
// Without a pre-check it is false.
func (p *precheck) allAlreadyDone(sel step.Selection, options map[string]map[string]string) bool {
	if p == nil {
		return false
	}
	for _, s := range sel.Steps {
		id := s.Info().ID
		if p.outcomes[id] != step.AlreadyDone || !maps.Equal(p.options[id], options[id]) {
			return false
		}
	}
	return true
}

// addedNotes explains each Step that the Selection added through Requires,
// e.g. "lazydocker requires Docker Engine, so it was added".
func addedNotes(sel step.Selection) []string {
	var notes []string
	for _, a := range sel.Added {
		by := ""
		for _, s := range sel.Steps {
			info := s.Info()
			for _, r := range info.Requires {
				if r == a.ID && by == "" {
					by = info.Title
				}
			}
		}
		notes = append(notes, fmt.Sprintf("%s requires %s, so it was added", by, a.Title))
	}
	return notes
}

func tildePath(path, home string) string {
	if home != "" && strings.HasPrefix(path, home+"/") {
		return "~" + path[len(home):]
	}
	return path
}

// lockedWriter serialises writes to the log from the runner and the hooks.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

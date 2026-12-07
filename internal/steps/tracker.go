package steps

import (
	"github.com/jnariai/jboot/internal/step"
)

// tracker records what a Step changed and turns it into a Report. Every
// change goes through do or try, which is where --dry-run is honoured.
type tracker struct {
	env     step.Env
	changed bool
	rep     step.Report
}

func newTracker(env step.Env) *tracker {
	if env.Stage == nil {
		env.Stage = func(string) {}
	}
	return &tracker{env: env}
}

func (t *tracker) stage(msg string) { t.env.Stage(msg) }

// do performs a change. In a dry run it only reports what it would do.
func (t *tracker) do(msg string, fn func() error) error {
	t.changed = true
	if t.env.DryRun {
		t.env.Stage("would " + msg)
		return nil
	}
	t.env.Stage(msg)
	return fn()
}

// try performs something that may or may not change the machine (an update),
// where only fn knows whether it did. In a dry run it reports and does nothing.
func (t *tracker) try(msg string, fn func() (changed bool, err error)) error {
	if t.env.DryRun {
		t.env.Stage("would " + msg)
		return nil
	}
	t.env.Stage(msg)
	changed, err := fn()
	if changed {
		t.changed = true
	}
	return err
}

// attempt performs a change whose failure is only a Warning (e.g. chsh): if fn
// fails, warning is recorded and nothing counts as changed. In a dry run it
// reports and counts as a change, like do. It returns false only when fn
// failed.
func (t *tracker) attempt(msg, warning string, fn func() error) bool {
	if t.env.DryRun {
		t.changed = true
		t.env.Stage("would " + msg)
		return true
	}
	t.env.Stage(msg)
	if err := fn(); err != nil {
		t.warn(warning)
		return false
	}
	t.changed = true
	return true
}

func (t *tracker) warn(msg string)     { t.rep.Warnings = append(t.rep.Warnings, msg) }
func (t *tracker) followUp(msg string) { t.rep.FollowUps = append(t.rep.FollowUps, msg) }
func (t *tracker) note(msg string)     { t.rep.Notes = append(t.rep.Notes, msg) }

// done builds the final Report: Failed if err, else Done or Already Done.
func (t *tracker) done(err error) step.Report {
	r := t.rep
	switch {
	case err != nil:
		r.Outcome = step.Failed
		r.Detail = err.Error()
	case t.changed:
		r.Outcome = step.Done
		if t.env.DryRun {
			r.Detail = "would change (dry run)"
		}
	default:
		r.Outcome = step.AlreadyDone
	}
	return r
}

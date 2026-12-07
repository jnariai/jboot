package ui

import (
	"context"
	"errors"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/jnariai/jboot/internal/run"
	"github.com/jnariai/jboot/internal/step"
)

// UI is the interactive interface on a terminal. It implements run.Interface.
type UI struct {
	in  io.Reader
	out io.Writer
	st  styles
}

var _ run.Interface = (*UI)(nil)

// New returns the interface reading keys from in and drawing on out. With
// color false nothing is coloured (--no-color / NO_COLOR), the forms
// included.
func New(in io.Reader, out io.Writer, color bool) *UI {
	r := lipgloss.NewRenderer(out)
	if !color {
		r.SetColorProfile(termenv.Ascii)
	}
	return &UI{in: in, out: out, st: newStyles(r)}
}

// Precheck runs check behind a "Checking your machine…" spinner.
func (u *UI) Precheck(ctx context.Context, check func(context.Context) step.Summary) (step.Summary, error) {
	var sum step.Summary
	err := u.background(ctx, "Checking your machine…", nil, func(ctx context.Context, _ step.Hooks) {
		sum = check(ctx)
	})
	return sum, err
}

// Progress runs execute and shows one line per Step while it runs.
func (u *UI) Progress(ctx context.Context, sel []step.Info, execute func(context.Context, step.Hooks) step.Summary) (step.Summary, error) {
	var sum step.Summary
	err := u.background(ctx, "", sel, func(ctx context.Context, h step.Hooks) {
		sum = execute(ctx, h)
	})
	return sum, err
}

// background runs work in a goroutine while the progress model is shown.
// work's Hooks feed the model. Ctrl-C (or a cancelled ctx) cancels work's
// context; background always waits for work to return, then reports
// run.ErrCancelled if the user cancelled.
func (u *UI) background(ctx context.Context, title string, sel []step.Info, work func(context.Context, step.Hooks)) error {
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	model := newProgress(u.st, title, sel, cancel)
	p := tea.NewProgram(model, tea.WithInput(u.in), tea.WithOutput(u.out), tea.WithContext(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		work(workCtx, step.Hooks{
			Started:  func(i step.Info) { p.Send(startedMsg(i)) },
			Stage:    func(i step.Info, msg string) { p.Send(stageMsg{i.ID, msg}) },
			Finished: func(r step.Result) { p.Send(finishedMsg(r)) },
		})
		p.Send(workDoneMsg{})
	}()
	_, err := p.Run()
	cancel() // the program can end early (SIGINT, SIGTERM): stop the work too
	<-done
	switch {
	case model.cancelled, ctx.Err() != nil, errors.Is(err, tea.ErrInterrupted), errors.Is(err, tea.ErrProgramKilled):
		return run.ErrCancelled
	}
	return err
}

// prompt runs a prompt model until it is answered or cancelled. Its last
// view (the answered, gray boxes) stays on the screen.
func (u *UI) prompt(ctx context.Context, m interface {
	tea.Model
	done() formState
}) error {
	_, err := tea.NewProgram(m, tea.WithInput(u.in), tea.WithOutput(u.out), tea.WithContext(ctx)).Run()
	switch {
	case m.done() == cancelled, ctx.Err() != nil, errors.Is(err, tea.ErrInterrupted), errors.Is(err, tea.ErrProgramKilled):
		return run.ErrCancelled
	}
	return err
}

// Checklist shows the visible Steps as a multi-select and returns the IDs
// ticked (none if the user ticked nothing).
func (u *UI) Checklist(ctx context.Context, items []run.ChecklistItem) ([]string, error) {
	m := newChecklist(u.st, items)
	if err := u.prompt(ctx, m); err != nil {
		return nil, err
	}
	return m.ids(), nil
}

// Ask asks every question, one at a time: a Yes/No toggle for a bool
// Option, a text input for a string one (required ones can't be empty).
func (u *UI) Ask(ctx context.Context, questions []run.Question) (map[string]map[string]string, error) {
	m := newAsk(u.st, questions)
	if err := u.prompt(ctx, m); err != nil {
		return nil, err
	}
	return m.answers(), nil
}

func required(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("this can't be empty")
	}
	return nil
}

// Summary writes the Lip Gloss Summary.
func (u *UI) Summary(w io.Writer, sum step.Summary, logPath string) {
	io.WriteString(w, renderSummary(u.st, sum, logPath))
}

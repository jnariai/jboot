package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/jnariai/jboot/internal/step"
)

// Messages from the work running in the background (step.Hooks → Send).
type (
	startedMsg  step.Info
	stageMsg    struct{ id, msg string }
	finishedMsg step.Result
	// workDoneMsg says the background work returned; the program quits.
	workDoneMsg struct{}
)

type rowState int

const (
	pending rowState = iota
	running
	finished
)

type row struct {
	info    step.Info
	state   rowState
	outcome step.Outcome
}

// progress is the Bubble Tea model of a Run in progress: a box with one
// line per Step of the Selection (a spinner while it runs, then ✔ ↺ ✘ ↷),
// the running Step's latest stage underneath and how many Steps are
// finished in its bottom border. Without Steps it is just the spinner and
// its title (the pre-check). Ctrl-C calls cancel once; the model keeps
// showing progress until the work returns.
type progress struct {
	st        styles
	title     string
	rows      []row
	stage     string
	spin      spinner.Model
	cancel    func()
	cancelled bool
	done      bool
	width     int
}

// dots is the spinner of Laravel Prompts.
var dots = spinner.Spinner{
	Frames: []string{"⠂", "⠒", "⠐", "⠰", "⠠", "⠤", "⠄", "⠆"},
	FPS:    time.Second / 12,
}

func newProgress(st styles, title string, steps []step.Info, cancel func()) *progress {
	p := &progress{st: st, title: title, cancel: cancel,
		spin: spinner.New(spinner.WithSpinner(dots), spinner.WithStyle(st.accent))}
	for _, info := range steps {
		p.rows = append(p.rows, row{info: info})
	}
	return p
}

func (p *progress) Init() tea.Cmd { return p.spin.Tick }

func (p *progress) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.width = msg.Width
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" && !p.cancelled {
			p.cancelled = true
			p.cancel()
		}
	case spinner.TickMsg:
		var cmd tea.Cmd
		p.spin, cmd = p.spin.Update(msg)
		return p, cmd
	case startedMsg:
		p.set(msg.ID, func(r *row) { r.state = running })
		p.stage = ""
	case stageMsg:
		p.stage = msg.msg
	case finishedMsg:
		p.set(msg.Info.ID, func(r *row) { r.state, r.outcome = finished, msg.Report.Outcome })
		p.stage = ""
	case workDoneMsg:
		p.done = true
		return p, tea.Quit
	}
	return p, nil
}

func (p *progress) set(id string, f func(*row)) {
	for i := range p.rows {
		if p.rows[i].info.ID == id {
			f(&p.rows[i])
		}
	}
}

// View draws the progress. Once the work is done it is empty, so the
// Summary printed next takes its place.
func (p *progress) View() string {
	if p.done {
		return ""
	}
	st := p.st
	var b strings.Builder
	if p.title != "" {
		b.WriteString(" " + p.spin.View() + " " + p.title + "\n")
	}
	if len(p.rows) > 0 {
		var lines []string
		n := 0
		for _, r := range p.rows {
			switch r.state {
			case pending:
				lines = append(lines, st.muted.Render("· "+r.info.Title))
			case running:
				lines = append(lines, p.spin.View()+" "+r.info.Title)
				if p.stage != "" {
					lines = append(lines, st.muted.Render("  "+p.stage))
				}
			case finished:
				n++
				lines = append(lines, st.symbol(r.outcome)+" "+r.info.Title)
			}
		}
		b.WriteString(box(boxWidth(p.width), "Setting up your machine", lines,
			fmt.Sprintf("%d/%d", n, len(p.rows)), st.muted, st.accent, st.muted))
	}
	if p.cancelled {
		b.WriteString(st.warn.Render("   cancelling…") + "\n")
	}
	return b.String()
}

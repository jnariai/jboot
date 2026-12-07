// Package ui is jboot's interactive interface: the
// pre-check spinner, the checklist, the Step Option questions, the progress
// view and the Lip Gloss Summary. It implements run.Interface; the Run
// lifecycle itself stays in internal/run.
package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/jnariai/jboot/internal/run"
	"github.com/jnariai/jboot/internal/step"
)

// styles are the interface's Lip Gloss styles, bound to one renderer so
// colours follow --no-color / NO_COLOR and the output's terminal.
type styles struct {
	outcome map[step.Outcome]lipgloss.Style
	warn    lipgloss.Style
	faint   lipgloss.Style
	bold    lipgloss.Style
	// accent marks what is active: a prompt's title, the checklist cursor,
	// the spinner. muted is for borders, hints and answered prompts.
	accent lipgloss.Style
	muted  lipgloss.Style
	cursor lipgloss.Style
	// plain says colours are off (--no-color / NO_COLOR, or no colour
	// support), so reverse video can't be used either.
	plain bool
}

func newStyles(r *lipgloss.Renderer) styles {
	color := func(c string) lipgloss.Style { return r.NewStyle().Foreground(lipgloss.Color(c)) }
	return styles{
		outcome: map[step.Outcome]lipgloss.Style{
			step.Done:        color("2"),
			step.AlreadyDone: color("6"),
			step.Failed:      color("1"),
			step.Skipped:     color("3"),
		},
		warn:   color("3"),
		faint:  r.NewStyle().Faint(true),
		bold:   r.NewStyle().Bold(true),
		accent: color("6"),
		muted:  color("8"),
		cursor: r.NewStyle().Reverse(true),
		plain:  r.ColorProfile() == termenv.Ascii,
	}
}

// symbol is an outcome's coloured mark.
func (s styles) symbol(o step.Outcome) string { return s.outcome[o].Render(run.Symbols[o]) }

// renderSummary renders the Summary. Without colours it is
// exactly run.PrintSummary's text.
func renderSummary(st styles, sum step.Summary, logPath string) string {
	width := 0
	for _, r := range sum.Results {
		width = max(width, lipgloss.Width(r.Info.Title))
	}
	var b strings.Builder
	b.WriteString("\n")
	for _, r := range sum.Results {
		rep := r.Report
		line := " " + st.symbol(rep.Outcome) + " " + r.Info.Title
		if d := run.Detail(rep, logPath); d != "" {
			pad := strings.Repeat(" ", width-lipgloss.Width(r.Info.Title))
			ds := st.faint
			if rep.Outcome == step.Failed {
				ds = st.outcome[step.Failed]
			}
			line += pad + "  " + ds.Render(d)
		}
		b.WriteString(line + "\n")
		for _, w := range rep.Warnings {
			fmt.Fprintf(&b, "     %s %s\n", st.warn.Render("⚠"), w)
		}
		for _, n := range rep.Notes {
			for _, l := range strings.Split(strings.TrimRight(n, "\n"), "\n") {
				fmt.Fprintf(&b, "     %s\n", l)
			}
		}
	}
	if f := sum.FollowUps(); len(f) > 0 {
		b.WriteString("\n " + st.bold.Render("Follow-ups") + "\n")
		for _, x := range f {
			fmt.Fprintf(&b, "  • %s\n", x)
		}
	}
	return b.String()
}

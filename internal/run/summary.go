package run

import (
	"fmt"
	"io"
	"strings"

	"github.com/jnariai/jboot/internal/step"
)

// Symbols are the Summary's outcome marks.
var Symbols = map[step.Outcome]string{
	step.Done: "✔", step.AlreadyDone: "↺", step.Failed: "✘", step.Skipped: "↷",
}

var colors = map[step.Outcome]string{
	step.Done: "32", step.AlreadyDone: "36", step.Failed: "31", step.Skipped: "33",
}

func paint(on bool, code, s string) string {
	if !on {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// PrintSummary writes the plain-text Summary: one line per
// Step, its Warnings and Notes underneath, then the Follow-ups. logPath, when
// not empty, ends every Failed line.
func PrintSummary(w io.Writer, sum step.Summary, logPath string, color bool) {
	width := 0
	for _, r := range sum.Results {
		width = max(width, len([]rune(r.Info.Title)))
	}
	fmt.Fprintln(w)
	for _, r := range sum.Results {
		rep := r.Report
		title := r.Info.Title + strings.Repeat(" ", width-len([]rune(r.Info.Title)))
		line := fmt.Sprintf(" %s %s  %s", paint(color, colors[rep.Outcome], Symbols[rep.Outcome]), title, Detail(rep, logPath))
		fmt.Fprintln(w, strings.TrimRight(line, " "))
		for _, warn := range rep.Warnings {
			fmt.Fprintf(w, "     %s %s\n", paint(color, "33", "⚠"), warn)
		}
		for _, n := range rep.Notes {
			for _, l := range strings.Split(strings.TrimRight(n, "\n"), "\n") {
				fmt.Fprintf(w, "     %s\n", l)
			}
		}
	}
	if f := sum.FollowUps(); len(f) > 0 {
		fmt.Fprintln(w, "\n Follow-ups")
		for _, x := range f {
			fmt.Fprintf(w, "  • %s\n", x)
		}
	}
}

// Detail is the text after a Step's title on its Summary line: why it was
// Skipped or Failed (ending in "see <log>" when logPath isn't empty), or
// "already done".
func Detail(rep step.Report, logPath string) string {
	switch rep.Outcome {
	case step.AlreadyDone:
		if rep.Detail == "" {
			return "already done"
		}
	case step.Skipped:
		return "skipped: " + rep.Detail
	case step.Failed:
		if logPath == "" {
			return rep.Detail
		}
		if rep.Detail == "" {
			return "see " + logPath
		}
		return rep.Detail + "; see " + logPath
	}
	return rep.Detail
}

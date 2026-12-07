// Command jboot sets up a fresh Debian/Ubuntu machine.
//
// Arguments and the Run lifecycle live in internal/run and the interactive
// interface in internal/ui; this file dispatches the commands.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mattn/go-isatty"

	"github.com/jnariai/jboot/internal/run"
	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/steps"
	"github.com/jnariai/jboot/internal/ui"
)

// version is set by GoReleaser at build time.
var version = "dev"

const usageHead = `jboot: set up a fresh Debian/Ubuntu machine

Usage:
  jboot                      interactive checklist
  jboot install <step>...    run the given Steps and what they Require
  jboot list                 list Steps
  jboot version

Flags:
  --all                      select every Step
  -y, --yes                  ask nothing: Step Options take their defaults or flag values
  --dry-run                  show what would happen, change nothing, no sudo
  --no-color                 no colours (NO_COLOR is respected too)
  -h, --help                 show this help

Step Options:
`

func usage() string {
	return usageHead + strings.Join(run.OptionUsage(infos()), "\n") + "\n"
}

func main() {
	tty := isTerminal(os.Stdin) && isTerminal(os.Stdout)
	os.Exit(runMain(os.Args[1:], tty, isTerminal(os.Stdout), os.Stdout, os.Stderr))
}

func isTerminal(f *os.File) bool {
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

// infos returns every Step's Info. Info never touches the System, so nil is fine.
func infos() []step.Info {
	all := steps.All(nil)
	res := make([]step.Info, len(all))
	for i, s := range all {
		res[i] = s.Info()
	}
	return res
}

// runMain runs jboot and returns the exit code. tty says whether stdin and
// stdout are both terminals; colorTTY whether stdout is one.
func runMain(args []string, tty, colorTTY bool, stdout, stderr io.Writer) int {
	a, err := run.Parse(args, infos())
	if err != nil {
		var u run.UsageError
		if errors.As(err, &u) {
			fmt.Fprintf(stderr, "jboot: %s\n\n%s", u.Msg, usage())
			return run.ExitUsage
		}
		fmt.Fprintln(stderr, "jboot:", err)
		return run.ExitFailed
	}
	if a.Help {
		fmt.Fprint(stdout, usage())
		return run.ExitOK
	}
	switch a.Command {
	case "version":
		fmt.Fprintln(stdout, version)
		return run.ExitOK
	case "list":
		list(stdout)
		return run.ExitOK
	}

	ids := a.Steps
	if a.All {
		ids = visibleIDs()
	}
	// The interactive interface needs a terminal; without one jboot behaves
	// as if --yes were given. Only `jboot` with no Steps
	// named shows the checklist.
	interactive := tty && !a.Yes
	if len(ids) == 0 && !(interactive && a.Command == "") {
		fmt.Fprintf(stderr, "jboot: name the Steps to install (`jboot install <step>...`) or use --all\n\n%s", usage())
		return run.ExitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// A second Ctrl-C kills jboot at once.
		stop()
	}()
	c := run.Config{
		IDs:     ids,
		DryRun:  a.DryRun,
		Options: a.Options,
		Color:   colorTTY && !a.NoColor && os.Getenv("NO_COLOR") == "",
		Version: version,
		Stdout:  stdout,
		Stderr:  stderr,
		// Hidden: CI's end-to-end tests read it (see e2e/).
		SummaryJSON: a.SummaryJSON,
	}
	if interactive {
		c.UI = ui.New(os.Stdin, stdout, c.Color)
	}
	return run.Install(ctx, run.RealMachine(), c)
}

func visibleIDs() []string {
	var ids []string
	for _, info := range infos() {
		if !info.Hidden {
			ids = append(ids, info.ID)
		}
	}
	return ids
}

func list(w io.Writer) {
	all := infos()
	hidden := map[string]bool{}
	for _, info := range all {
		hidden[info.ID] = info.Hidden
	}
	group := ""
	for _, info := range all {
		if info.Hidden {
			continue
		}
		if info.Group != group {
			if group != "" {
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, info.Group)
			group = info.Group
		}
		var req []string
		for _, r := range info.Requires {
			if !hidden[r] {
				req = append(req, r)
			}
		}
		suffix := ""
		if len(req) > 0 {
			suffix = "  (requires " + strings.Join(req, ", ") + ")"
		}
		fmt.Fprintf(w, "  %-12s %s%s\n", info.ID, info.Description, suffix)
	}
}

// Package run is jboot's command line in plain mode: parsing arguments and
// Step Option flags, and one Run's lifecycle from Preflight to the Summary
// and the exit code.
package run

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jnariai/jboot/internal/step"
)

// Args is a parsed command line.
type Args struct {
	// Command is "", "install", "list" or "version". "" is the interactive
	// checklist (or, with --all, an install of every visible Step).
	Command string
	// Steps are the Step IDs named after `install`.
	Steps   []string
	All     bool
	Yes     bool
	DryRun  bool
	NoColor bool
	Help    bool
	// SummaryJSON is the hidden --summary-json <path>: where to write the
	// Summary as JSON, for the end-to-end tests (see WriteSummaryJSON).
	SummaryJSON string
	// Options holds the Step Option values set by flags, by Step ID then Key.
	Options map[string]map[string]string
}

// UsageError is bad usage: the Run exits 2.
type UsageError struct{ Msg string }

func (e UsageError) Error() string { return e.Msg }

func usageErrorf(format string, a ...any) error { return UsageError{fmt.Sprintf(format, a...)} }

// summaryJSONFlag is hidden: it is for CI, not users, so the help leaves it out.
const summaryJSONFlag = "--summary-json"

var commands = map[string]bool{"install": true, "list": true, "version": true}

// optionFlag is a Step Option reachable from the command line.
type optionFlag struct {
	stepID string
	opt    step.Option
}

func optionFlags(infos []step.Info) map[string]optionFlag {
	out := map[string]optionFlag{}
	for _, info := range infos {
		for _, o := range info.Options {
			if o.Flag != "" {
				out[o.Flag] = optionFlag{info.ID, o}
			}
		}
	}
	return out
}

// Parse parses the command line. infos are every Step's Info: they give the
// known Step IDs and the Step Option flags (Option.Flag). A bool Option flag
// sets the opposite of the Option's Default; a string Option flag takes a
// value, as `--flag value` or `--flag=value`.
func Parse(args []string, infos []step.Info) (Args, error) {
	var a Args
	flags := optionFlags(infos)
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		global := map[string]*bool{
			"-h": &a.Help, "--help": &a.Help,
			"-y": &a.Yes, "--yes": &a.Yes,
			"--all": &a.All, "--dry-run": &a.DryRun, "--no-color": &a.NoColor,
		}
		if p, ok := global[name]; ok {
			if hasValue {
				return Args{}, usageErrorf("%s takes no value", name)
			}
			*p = true
			continue
		}
		if name == summaryJSONFlag {
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return Args{}, usageErrorf("%s needs a path", name)
				}
				i++
				value = args[i]
			}
			if value == "" {
				return Args{}, usageErrorf("%s needs a path", name)
			}
			a.SummaryJSON = value
			continue
		}
		f, ok := flags[name]
		if !ok {
			return Args{}, usageErrorf("unknown option: %s", name)
		}
		switch f.opt.Kind {
		case step.KindBool:
			if hasValue {
				return Args{}, usageErrorf("%s takes no value", name)
			}
			value = opposite(f.opt.Default)
		case step.KindString:
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return Args{}, usageErrorf("%s needs a value (%s <value> or %s=<value>)", name, name, name)
				}
				i++
				value = args[i]
			}
		default:
			return Args{}, fmt.Errorf("internal error: option %s.%s has no kind", f.stepID, f.opt.Key)
		}
		if a.Options == nil {
			a.Options = map[string]map[string]string{}
		}
		if a.Options[f.stepID] == nil {
			a.Options[f.stepID] = map[string]string{}
		}
		a.Options[f.stepID][f.opt.Key] = value
	}

	if len(positional) > 0 {
		a.Command = positional[0]
		if !commands[a.Command] {
			return Args{}, usageErrorf("unknown command: %s", a.Command)
		}
		positional = positional[1:]
	}
	if a.Command != "install" && len(positional) > 0 {
		cmd := a.Command
		if cmd == "" {
			cmd = "jboot"
		}
		return Args{}, usageErrorf("%s takes no arguments (did you mean `jboot install %s`?)", cmd, strings.Join(positional, " "))
	}
	known := map[string]bool{}
	for _, info := range infos {
		known[info.ID] = true
	}
	for _, id := range positional {
		if !known[id] {
			return Args{}, usageErrorf("unknown step %q; see `jboot list`", id)
		}
	}
	if len(positional) > 0 {
		a.Steps = positional
	}
	return a, nil
}

// opposite is the value a bool Option flag sets: the opposite of the Default.
func opposite(def string) string {
	if def == "true" {
		return "false"
	}
	return "true"
}

// OptionValues returns the Step Option values for the given Steps: each
// Option's Default, replaced by any value a flag set. Values for Steps not in
// infos are dropped. A required string Option left empty stays empty; the
// Step decides that it Failed.
func OptionValues(infos []step.Info, fromFlags map[string]map[string]string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, info := range infos {
		if len(info.Options) == 0 {
			continue
		}
		vals := map[string]string{}
		for _, o := range info.Options {
			vals[o.Key] = o.Default
			if v, ok := fromFlags[info.ID][o.Key]; ok {
				vals[o.Key] = v
			}
		}
		out[info.ID] = vals
	}
	return out
}

// OptionUsage describes the Step Option flags for the help text, one line
// each, sorted by flag.
func OptionUsage(infos []step.Info) []string {
	flags := optionFlags(infos)
	names := make([]string, 0, len(flags))
	for n := range flags {
		names = append(names, n)
	}
	sort.Strings(names)
	var lines []string
	for _, n := range names {
		f := flags[n]
		left := n
		effect := fmt.Sprintf("%s.%s", f.stepID, f.opt.Key)
		if f.opt.Kind == step.KindBool {
			effect += " = " + opposite(f.opt.Default)
		} else {
			left += " <value>"
		}
		lines = append(lines, fmt.Sprintf("  %-26s %s (%s)", left, effect, f.opt.Question))
	}
	return lines
}

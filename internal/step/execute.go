package step

import (
	"context"
	"fmt"
	"strings"
)

// Hooks let the interface follow a Run. Any field may be nil.
type Hooks struct {
	Started  func(Info)
	Stage    func(info Info, msg string)
	Finished func(Result)
}

// Execute runs every Step of the Selection in order and returns the Summary.
// A Step whose Requires did not succeed is Skipped without running. A Step
// that panics is Failed. Once ctx is cancelled, remaining Steps are Skipped.
// options maps Step ID to that Step's Option values.
func Execute(ctx context.Context, sel Selection, dryRun bool, options map[string]map[string]string, h Hooks) Summary {
	outcomes := map[string]Outcome{}
	titles := map[string]string{}
	var sum Summary

	for _, s := range sel.Steps {
		info := s.Info()
		titles[info.ID] = info.Title

		var rep Report
		if blocker, ok := firstUnsucceeded(info.Requires, outcomes); ok {
			rep = Report{Outcome: Skipped, Detail: "requires " + titleOr(titles, blocker)}
		} else if ctx.Err() != nil {
			rep = Report{Outcome: Skipped, Detail: "cancelled"}
		} else {
			if h.Started != nil {
				h.Started(info)
			}
			env := Env{
				DryRun:  dryRun,
				Options: options[info.ID],
				Stage: func(msg string) {
					if h.Stage != nil {
						h.Stage(info, msg)
					}
				},
			}
			rep = runSafely(ctx, s, env)
		}

		outcomes[info.ID] = rep.Outcome
		res := Result{Info: info, Report: rep}
		sum.Results = append(sum.Results, res)
		if h.Finished != nil {
			h.Finished(res)
		}
	}
	return sum
}

func runSafely(ctx context.Context, s Step, env Env) (rep Report) {
	defer func() {
		if r := recover(); r != nil {
			rep = Report{Outcome: Failed, Detail: fmt.Sprintf("internal error: %v", r)}
		}
	}()
	rep = s.Run(ctx, env)
	switch rep.Outcome {
	case Done, AlreadyDone, Failed:
	default:
		rep = Report{Outcome: Failed, Detail: fmt.Sprintf("internal error: step returned outcome %v", rep.Outcome)}
	}
	return rep
}

func firstUnsucceeded(requires []string, outcomes map[string]Outcome) (string, bool) {
	for _, id := range requires {
		if !outcomes[id].succeeded() {
			return id, true
		}
	}
	return "", false
}

func titleOr(titles map[string]string, id string) string {
	if t := titles[id]; t != "" {
		return t
	}
	return id
}

// Summary is the end-of-Run report.
type Summary struct {
	Results []Result
}

// AnyFailed reports whether any Step Failed, which makes the Run exit 1.
func (s Summary) AnyFailed() bool {
	for _, r := range s.Results {
		if r.Report.Outcome == Failed {
			return true
		}
	}
	return false
}

// FollowUps returns every Step's Follow-ups in Run order, without duplicates.
func (s Summary) FollowUps() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range s.Results {
		for _, f := range r.Report.FollowUps {
			key := strings.TrimSpace(f)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, f)
		}
	}
	return out
}

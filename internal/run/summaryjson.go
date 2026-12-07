package run

import (
	"encoding/json"
	"os"

	"github.com/jnariai/jboot/internal/step"
)

// SummaryJSON is the Summary as the hidden --summary-json flag writes it, so
// the end-to-end tests check outcomes without parsing the Summary text.
type SummaryJSON struct {
	ExitCode  int        `json:"exit_code"`
	DryRun    bool       `json:"dry_run"`
	Steps     []StepJSON `json:"steps"`
	FollowUps []string   `json:"follow_ups"`
}

// StepJSON is one Step of the Selection, in Selection order. Outcome is one
// of "done", "already_done", "failed" and "skipped".
type StepJSON struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Outcome   string   `json:"outcome"`
	Detail    string   `json:"detail,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	FollowUps []string `json:"follow_ups,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

var outcomeNames = map[step.Outcome]string{
	step.Done: "done", step.AlreadyDone: "already_done", step.Failed: "failed", step.Skipped: "skipped",
}

// NewSummaryJSON converts a Run's Summary and exit code.
func NewSummaryJSON(sum step.Summary, dryRun bool, code int) SummaryJSON {
	out := SummaryJSON{ExitCode: code, DryRun: dryRun, Steps: []StepJSON{}, FollowUps: sum.FollowUps()}
	if out.FollowUps == nil {
		out.FollowUps = []string{}
	}
	for _, r := range sum.Results {
		name, ok := outcomeNames[r.Report.Outcome]
		if !ok {
			name = "unknown"
		}
		out.Steps = append(out.Steps, StepJSON{
			ID: r.Info.ID, Title: r.Info.Title, Outcome: name, Detail: r.Report.Detail,
			Warnings: r.Report.Warnings, FollowUps: r.Report.FollowUps, Notes: r.Report.Notes,
		})
	}
	return out
}

// writeSummaryJSON writes s to path, indented, ending in a newline.
func writeSummaryJSON(path string, s SummaryJSON) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

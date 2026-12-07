package steps

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jnariai/jboot/internal/step"
)

func TestTracker(t *testing.T) {
	boom := errors.New("boom")
	// Each case drives the tracker; call() counts how often a change fn ran.
	tests := []struct {
		name       string
		dryRun     bool
		run        func(tr *tracker, call func()) error // returns the error passed to done
		wantCalls  int
		wantReport step.Report
		wantStages []string
	}{
		{
			name:       "nothing to change",
			run:        func(*tracker, func()) error { return nil },
			wantReport: step.Report{Outcome: step.AlreadyDone},
		},
		{
			name: "do changes",
			run: func(tr *tracker, call func()) error {
				return tr.do("install git", func() error { call(); return nil })
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.Done},
			wantStages: []string{"install git"},
		},
		{
			name:   "dry run never calls fn and reports Done (dry run)",
			dryRun: true,
			run: func(tr *tracker, call func()) error {
				return tr.do("install git", func() error { call(); return boom })
			},
			wantReport: step.Report{Outcome: step.Done, Detail: "would change (dry run)"},
			wantStages: []string{"would install git"},
		},
		{
			name:       "dry run with nothing to change",
			dryRun:     true,
			run:        func(*tracker, func()) error { return nil },
			wantReport: step.Report{Outcome: step.AlreadyDone},
		},
		{
			name: "error reports Failed with the message",
			run: func(tr *tracker, call func()) error {
				return tr.do("install git", func() error { call(); return boom })
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.Failed, Detail: "boom"},
			wantStages: []string{"install git"},
		},
		{
			name: "try without a change",
			run: func(tr *tracker, call func()) error {
				return tr.try("update plugins", func() (bool, error) { call(); return false, nil })
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.AlreadyDone},
			wantStages: []string{"update plugins"},
		},
		{
			name: "try with a change",
			run: func(tr *tracker, call func()) error {
				return tr.try("update plugins", func() (bool, error) { call(); return true, nil })
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.Done},
			wantStages: []string{"update plugins"},
		},
		{
			name: "try error reports Failed",
			run: func(tr *tracker, call func()) error {
				return tr.try("update plugins", func() (bool, error) { call(); return false, boom })
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.Failed, Detail: "boom"},
			wantStages: []string{"update plugins"},
		},
		{
			name:   "try in a dry run never calls fn",
			dryRun: true,
			run: func(tr *tracker, call func()) error {
				return tr.try("update plugins", func() (bool, error) { call(); return true, boom })
			},
			wantReport: step.Report{Outcome: step.AlreadyDone},
			wantStages: []string{"would update plugins"},
		},
		{
			name: "attempt that succeeds is a change",
			run: func(tr *tracker, call func()) error {
				tr.attempt("change shell", "couldn't", func() error { call(); return nil })
				return nil
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.Done},
			wantStages: []string{"change shell"},
		},
		{
			name: "attempt that fails is a Warning, not a change",
			run: func(tr *tracker, call func()) error {
				tr.attempt("change shell", "couldn't", func() error { call(); return boom })
				return nil
			},
			wantCalls:  1,
			wantReport: step.Report{Outcome: step.AlreadyDone, Warnings: []string{"couldn't"}},
			wantStages: []string{"change shell"},
		},
		{
			name:   "attempt in a dry run never calls fn and counts as a change",
			dryRun: true,
			run: func(tr *tracker, call func()) error {
				tr.attempt("change shell", "couldn't", func() error { call(); return boom })
				return nil
			},
			wantReport: step.Report{Outcome: step.Done, Detail: "would change (dry run)"},
			wantStages: []string{"would change shell"},
		},
		{
			name: "warnings, follow-ups and notes are kept",
			run: func(tr *tracker, _ func()) error {
				tr.warn("w")
				tr.followUp("f")
				tr.note("n")
				return nil
			},
			wantReport: step.Report{Outcome: step.AlreadyDone, Warnings: []string{"w"}, FollowUps: []string{"f"}, Notes: []string{"n"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stages []string
			calls := 0
			tr := newTracker(step.Env{DryRun: tt.dryRun, Stage: func(m string) { stages = append(stages, m) }})
			got := tr.done(tt.run(tr, func() { calls++ }))
			if calls != tt.wantCalls {
				t.Errorf("fn called %d times, want %d", calls, tt.wantCalls)
			}
			if !reflect.DeepEqual(got, tt.wantReport) {
				t.Errorf("report = %+v, want %+v", got, tt.wantReport)
			}
			if !reflect.DeepEqual(stages, tt.wantStages) {
				t.Errorf("stages = %q, want %q", stages, tt.wantStages)
			}
		})
	}
}

func TestTrackerNilStage(t *testing.T) {
	tr := newTracker(step.Env{})
	tr.stage("checking")
	if err := tr.do("x", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

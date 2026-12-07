package steps

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

func TestBase(t *testing.T) {
	installed := systemtest.Result{Stdout: "installed"}
	tests := []struct {
		name        string
		dryRun      bool
		script      func(e *systemtest.Exec)
		wantOutcome step.Outcome
		wantDetail  string // substring
		wantApt     []string
	}{
		{
			name:        "all installed",
			script:      func(e *systemtest.Exec) { e.On("dpkg-query", installed) },
			wantOutcome: step.AlreadyDone,
		},
		{
			name: "one missing installs only that one",
			script: func(e *systemtest.Exec) {
				e.On("dpkg-query", installed)
				e.On("dpkg-query -W -f=${db:Status-Status} curl", systemtest.Result{Err: "exit status 1", Stderr: "no packages found matching curl"})
			},
			wantOutcome: step.Done,
			wantApt: []string{
				"root: apt-get update",
				"root: apt-get install -y --no-install-recommends curl",
			},
		},
		{
			name: "all missing",
			script: func(e *systemtest.Exec) {
				e.On("dpkg-query", systemtest.Result{Stdout: "not-installed"})
			},
			wantOutcome: step.Done,
			wantApt: []string{
				"root: apt-get update",
				"root: apt-get install -y --no-install-recommends git curl ca-certificates",
			},
		},
		{
			name: "apt failure",
			script: func(e *systemtest.Exec) {
				e.On("dpkg-query", systemtest.Result{Err: "exit status 1"})
				e.On("root: apt-get install", systemtest.Result{Err: "exit status 100", Stderr: "E: Unable to locate package git"})
			},
			wantOutcome: step.Failed,
			wantDetail:  "Unable to locate package git",
			wantApt: []string{
				"root: apt-get update",
				"root: apt-get install -y --no-install-recommends git curl ca-certificates",
			},
		},
		{
			name: "apt update failure",
			script: func(e *systemtest.Exec) {
				e.On("dpkg-query", systemtest.Result{Err: "exit status 1"})
				e.On("root: apt-get update", systemtest.Result{Err: "exit status 100", Stderr: "E: network unreachable"})
			},
			wantOutcome: step.Failed,
			wantDetail:  "network unreachable",
			wantApt:     []string{"root: apt-get update"},
		},
		{
			name:   "dry run with something missing runs no apt-get",
			dryRun: true,
			script: func(e *systemtest.Exec) {
				e.On("dpkg-query", systemtest.Result{Err: "exit status 1"})
			},
			wantOutcome: step.Done,
			wantDetail:  "(dry run)",
		},
		{
			name:        "dry run with all installed",
			dryRun:      true,
			script:      func(e *systemtest.Exec) { e.On("dpkg-query", installed) },
			wantOutcome: step.AlreadyDone,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &systemtest.Exec{}
			tt.script(fake)
			sys := system.New(system.Facts{}, fake, t.TempDir())

			rep := Base{sys}.Run(context.Background(), step.Env{DryRun: tt.dryRun, Stage: func(string) {}})

			if rep.Outcome != tt.wantOutcome {
				t.Errorf("outcome = %v (%s), want %v", rep.Outcome, rep.Detail, tt.wantOutcome)
			}
			if !strings.Contains(rep.Detail, tt.wantDetail) {
				t.Errorf("detail = %q, want it to contain %q", rep.Detail, tt.wantDetail)
			}
			var apt []string
			for _, l := range fake.Lines() {
				if strings.Contains(l, "apt-get") {
					apt = append(apt, l)
				}
			}
			if !reflect.DeepEqual(apt, tt.wantApt) {
				t.Errorf("apt-get commands = %q, want %q", apt, tt.wantApt)
			}
			if n := fake.Count("dpkg-query"); n != len(basePackages) {
				t.Errorf("dpkg-query ran %d times, want %d", n, len(basePackages))
			}
		})
	}
}

func TestBaseInfoWithoutSystem(t *testing.T) {
	info := Base{}.Info()
	if info.ID != "base" || !info.Hidden {
		t.Errorf("Info() = %+v, want hidden base", info)
	}
}

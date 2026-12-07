package systemtest

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jnariai/jboot/internal/system"
)

var _ system.Exec = (*Exec)(nil)

func TestExec(t *testing.T) {
	ctx := context.Background()
	e := (&Exec{}).
		On("git", Result{Stdout: "any git"}).
		On("git rev-parse", Result{Stdout: "abc"}).
		On("root: id", Result{Stdout: "root id"}).
		On("false", Result{Err: "exit status 1", Stderr: "boom"})

	tests := []struct {
		cmd        system.Cmd
		wantStdout string
		wantErr    bool
	}{
		{cmd: system.Cmd{Name: "git", Args: []string{"rev-parse", "HEAD"}}, wantStdout: "abc"},
		{cmd: system.Cmd{Name: "git", Args: []string{"pull"}}, wantStdout: "any git"},
		{cmd: system.Cmd{Name: "git", Args: []string{"rev-parsex"}}, wantStdout: "any git"},
		{cmd: system.Cmd{Name: "gitx"}, wantStdout: ""},
		{cmd: system.Cmd{Name: "git", Root: true}, wantStdout: "any git"},
		{cmd: system.Cmd{Name: "id"}, wantStdout: ""},
		{cmd: system.Cmd{Name: "id", Root: true}, wantStdout: "root id"},
		{cmd: system.Cmd{Name: "false"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(Line(tt.cmd), func(t *testing.T) {
			out, err := e.Run(ctx, tt.cmd)
			if out.Stdout != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", out.Stdout, tt.wantStdout)
			}
			var ce *system.CommandError
			if tt.wantErr != errors.As(err, &ce) {
				t.Errorf("err = %v, want CommandError: %v", err, tt.wantErr)
			}
			if ce != nil && ce.Stderr != "boom" {
				t.Errorf("stderr = %q", ce.Stderr)
			}
		})
	}
	if got := e.Count("git"); got != 4 {
		t.Errorf("Count(git) = %d, want 4", got)
	}
	if got := e.Count("root: git"); got != 1 {
		t.Errorf("Count(root: git) = %d, want 1", got)
	}
}

func TestExecLatestRuleWinsTies(t *testing.T) {
	e := (&Exec{}).On("x", Result{Stdout: "1"}).On("x", Result{Stdout: "2"})
	out, _ := e.Run(context.Background(), system.Cmd{Name: "x"})
	if out.Stdout != "2" {
		t.Errorf("stdout = %q, want the later rule", out.Stdout)
	}
}

func TestExecCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := &Exec{}
	if _, err := e.Run(ctx, system.Cmd{Name: "x"}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(e.Lines(), []string(nil)) {
		t.Errorf("cancelled command was recorded: %q", e.Lines())
	}
}

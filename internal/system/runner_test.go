package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRunnerCommand(t *testing.T) {
	tests := []struct {
		name     string
		useSudo  bool
		cmd      Cmd
		wantName string
		wantArgs []string
		wantEnv  []string
	}{
		{
			name:     "user command",
			useSudo:  true,
			cmd:      Cmd{Name: "git", Args: []string{"pull"}, Env: []string{"K=V"}},
			wantName: "git", wantArgs: []string{"pull"}, wantEnv: []string{"K=V"},
		},
		{
			name:     "root command through sudo passes env through env",
			useSudo:  true,
			cmd:      Cmd{Name: "apt-get", Args: []string{"update"}, Root: true, Env: []string{"K=V", "A=B"}},
			wantName: "sudo", wantArgs: []string{"-n", "env", "K=V", "A=B", "apt-get", "update"},
		},
		{
			name:     "root command through sudo without env",
			useSudo:  true,
			cmd:      Cmd{Name: "systemctl", Args: []string{"enable", "--now", "docker"}, Root: true},
			wantName: "sudo", wantArgs: []string{"-n", "systemctl", "enable", "--now", "docker"},
		},
		{
			name:     "root command when jboot is root",
			useSudo:  false,
			cmd:      Cmd{Name: "apt-get", Args: []string{"update"}, Root: true, Env: []string{"K=V"}},
			wantName: "apt-get", wantArgs: []string{"update"}, wantEnv: []string{"K=V"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &Runner{UseSudo: tt.useSudo}
			name, args, env := r.command(tt.cmd)
			if name != tt.wantName || !reflect.DeepEqual(args, tt.wantArgs) || !reflect.DeepEqual(env, tt.wantEnv) {
				t.Errorf("got %q %q env %q, want %q %q env %q", name, args, env, tt.wantName, tt.wantArgs, tt.wantEnv)
			}
		})
	}
}

func TestRunnerRun(t *testing.T) {
	var log bytes.Buffer
	r := &Runner{Log: &log}
	out, err := r.Run(context.Background(), Cmd{
		Name: "sh",
		Args: []string{"-c", `printf '%s' "$JBOOT_TEST"; printf 'to stderr' >&2`},
		Root: true, // UseSudo is off, as when jboot is root: runs directly
		Env:  []string{"JBOOT_TEST=hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Stdout != "hello" || out.Stderr != "to stderr" {
		t.Errorf("out = %+v", out)
	}
	for _, want := range []string{"$ sh -c", "hello\n", "to stderr\n# ok"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log does not contain %q:\n%s", want, log.String())
		}
	}
}

func TestRunnerRunFailure(t *testing.T) {
	var log bytes.Buffer
	r := &Runner{Log: &log}
	_, err := r.Run(context.Background(), Cmd{
		Name: "sh",
		Args: []string{"-c", `for i in 1 2 3 4 5; do echo "line $i" >&2; done; exit 3`},
	})
	var ce *CommandError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v (%T), want *CommandError", err, err)
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "sh -c: exit status 3") {
		t.Errorf("message %q should start with the command and exit status", msg)
	}
	if !strings.HasSuffix(msg, "line 3 | line 4 | line 5") || strings.Contains(msg, "line 2") {
		t.Errorf("message %q should end with the last three stderr lines only", msg)
	}
	if !strings.Contains(log.String(), "line 1") || !strings.Contains(log.String(), "# exit status 3") {
		t.Errorf("log misses output or status:\n%s", log.String())
	}
}

func TestRunnerRunCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := (&Runner{}).Run(ctx, Cmd{Name: "sleep", Args: []string{"10"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v; the command was not killed", d)
	}
}

func TestOpenLog(t *testing.T) {
	home := t.TempDir()
	f, err := OpenLog(home, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := filepath.Join(home, ".cache", "jboot", "run-20260102-030405.log")
	if f.Name() != want {
		t.Errorf("log path = %q, want %q", f.Name(), want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
}

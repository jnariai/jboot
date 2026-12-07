package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/steps"
	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

type fakeStep struct {
	info step.Info
	run  func(context.Context, step.Env) step.Report
}

func (f fakeStep) Info() step.Info { return f.info }
func (f fakeStep) Run(ctx context.Context, env step.Env) step.Report {
	if f.run != nil {
		return f.run(ctx, env)
	}
	return step.Report{Outcome: step.Done}
}

type offline struct{}

func (offline) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, errors.New("no network in tests")
}

// harness is a fake Machine plus what it observed.
type harness struct {
	facts   system.Facts
	exec    *systemtest.Exec
	sudo    int
	sudoErr error
	steps   func(*system.System) []step.Step
	sys     *system.System
	useSudo bool
	stdout  bytes.Buffer
	stderr  bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Setenv("TMPDIR", t.TempDir())
	return &harness{
		facts: system.Facts{OSID: "ubuntu", VersionID: "24.04", HasApt: true, HasSudo: true,
			Arch: "amd64", User: "me", Home: t.TempDir()},
		exec: &systemtest.Exec{},
	}
}

func (h *harness) machine() Machine {
	return Machine{
		Detect: func() (system.Facts, error) { return h.facts, nil },
		Exec: func(_ io.Writer, useSudo bool) system.Exec {
			h.useSudo = useSudo
			return h.exec
		},
		AcquireSudo: func(context.Context) error { h.sudo++; return h.sudoErr },
		Steps: func(sys *system.System) []step.Step {
			h.sys = sys
			// Tests never reach the network (e.g. the GitHub API lookups of
			// lazygit and lazydocker).
			sys.HTTP = &http.Client{Transport: offline{}}
			if h.steps != nil {
				return h.steps(sys)
			}
			return steps.All(sys)
		},
		Now: func() time.Time { return time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC) },
	}
}

func (h *harness) install(ctx context.Context, c Config) int {
	c.Stdout, c.Stderr = &h.stdout, &h.stderr
	return Install(ctx, h.machine(), c)
}

func (h *harness) logs() []string {
	m, _ := filepath.Glob(filepath.Join(h.facts.Home, ".cache", "jboot", "*.log"))
	return m
}

func TestInstallDryRunOfEverything(t *testing.T) {
	h := newHarness(t)
	h.exec.On("dpkg-query", systemtest.Result{Stdout: "installed"})
	ids := []string{"zsh", "ssh", "docker", "lazydocker", "lazygit"}
	code := h.install(context.Background(), Config{IDs: ids, DryRun: true})
	if h.sudo != 0 {
		t.Error("a dry run asked for sudo")
	}
	if len(h.logs()) != 0 {
		t.Errorf("a dry run wrote a log: %v", h.logs())
	}
	if entries, _ := os.ReadDir(h.facts.Home); len(entries) != 0 {
		t.Errorf("a dry run changed $HOME: %v", entries)
	}
	for _, c := range h.exec.Cmds() {
		if c.Root {
			t.Errorf("a dry run ran a root command: %s", systemtest.Line(c))
		}
	}
	if tmp, _ := os.ReadDir(os.Getenv("TMPDIR")); len(tmp) != 0 {
		t.Errorf("temp dir not removed: %v", tmp)
	}
	out := h.stdout.String()
	if !strings.Contains(out, "↺ Base packages") {
		t.Errorf("Base should be Already Done:\n%s", out)
	}
	// docker Fails because the fake machine has no systemd (so lazydocker is
	// Skipped), ssh has no identity and lazygit can't reach the GitHub API
	// offline.
	if code != ExitFailed {
		t.Errorf("exit = %d, want %d", code, ExitFailed)
	}
	if !strings.Contains(out, "Docker needs it") || !strings.Contains(out, "skipped: requires Docker Engine") {
		t.Errorf("docker should Fail without systemd and Skip lazydocker:\n%s", out)
	}
	if !strings.Contains(out, "couldn't look up the latest lazygit release") {
		t.Errorf("lazygit should Fail offline without touching the network:\n%s", out)
	}
}

func TestInstallLifecycle(t *testing.T) {
	h := newHarness(t)
	var gotEnv step.Env
	h.steps = func(sys *system.System) []step.Step {
		return []step.Step{
			fakeStep{info: step.Info{ID: "base", Title: "Base packages", Hidden: true}, run: func(ctx context.Context, env step.Env) step.Report {
				if sys.Exec == nil || sys.TempDir == "" {
					t.Error("Step runs before the System is ready")
				}
				if _, err := os.Stat(sys.TempDir); err != nil {
					t.Errorf("temp dir: %v", err)
				}
				sys.Run(ctx, "true")
				env.Stage("checking")
				return step.Report{Outcome: step.AlreadyDone}
			}},
			fakeStep{info: step.Info{ID: "ssh", Title: "SSH key", Requires: []string{"base"}, Options: []step.Option{
				{Key: "email", Kind: step.KindString, Flag: "--ssh-email"},
				{Key: "name", Kind: step.KindString, Default: "def", Flag: "--ssh-name"},
			}}, run: func(_ context.Context, env step.Env) step.Report {
				gotEnv = env
				return step.Report{Outcome: step.Failed, Detail: "pass --ssh-email/--ssh-name"}
			}},
		}
	}
	code := h.install(context.Background(), Config{IDs: []string{"ssh"}, Options: opts{"ssh": {"name": "Jo"}}})
	if code != ExitFailed {
		t.Errorf("exit = %d, want 1", code)
	}
	if h.sudo != 1 || !h.useSudo {
		t.Errorf("sudo acquired %d times, useSudo=%t; want once, true", h.sudo, h.useSudo)
	}
	if want := map[string]string{"email": "", "name": "Jo"}; !reflect.DeepEqual(gotEnv.Options, want) || gotEnv.DryRun {
		t.Errorf("env = %+v, want options %v", gotEnv, want)
	}
	logs := h.logs()
	if len(logs) != 1 || filepath.Base(logs[0]) != "run-20261207-101500.log" {
		t.Fatalf("logs = %v", logs)
	}
	out := h.stdout.String()
	for _, want := range []string{"==> Base packages", "    checking", "✘ SSH key        pass --ssh-email/--ssh-name; see ~/.cache/jboot/run-20261207-101500.log"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	log, _ := os.ReadFile(logs[0])
	for _, want := range []string{"==> Base packages", "✘ SSH key"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	if tmp, _ := os.ReadDir(os.Getenv("TMPDIR")); len(tmp) != 0 {
		t.Errorf("temp dir not removed: %v", tmp)
	}
}

func TestInstallOutcomes(t *testing.T) {
	tests := []struct {
		name     string
		facts    func(*system.Facts)
		dryRun   bool
		outcome  step.Outcome
		sudoErr  error
		wantCode int
		wantSudo int
		wantRan  bool
		wantErr  string
	}{
		{"all good", nil, false, step.Done, nil, ExitOK, 1, true, ""},
		{"warnings print and continue", func(f *system.Facts) { f.OSID, f.PrettyName = "mint", "Linux Mint 22" }, false, step.Done, nil, ExitOK, 1, true, "warning: Linux Mint 22 is untested"},
		{"root outside a container is refused", func(f *system.Facts) { f.Root = true }, false, step.Done, nil, ExitFailed, 0, false, "normal user"},
		{"no apt is refused", func(f *system.Facts) { f.HasApt = false }, false, step.Done, nil, ExitFailed, 0, false, "only Debian and Ubuntu"},
		{"root in a container needs no sudo", func(f *system.Facts) { f.Root, f.Container = true, true }, false, step.Done, nil, ExitOK, 0, true, ""},
		{"sudo refused", nil, false, step.Done, os.ErrPermission, ExitFailed, 1, false, "jboot: sudo:"},
		{"dry run needs no sudo", nil, true, step.Done, nil, ExitOK, 0, true, ""},
		{"a Failed Step exits 1", nil, false, step.Failed, nil, ExitFailed, 1, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			if tt.facts != nil {
				tt.facts(&h.facts)
			}
			h.sudoErr = tt.sudoErr
			ran := false
			h.steps = func(*system.System) []step.Step {
				return []step.Step{fakeStep{info: step.Info{ID: "x", Title: "X"}, run: func(context.Context, step.Env) step.Report {
					ran = true
					return step.Report{Outcome: tt.outcome}
				}}}
			}
			code := h.install(context.Background(), Config{IDs: []string{"x"}, DryRun: tt.dryRun})
			if code != tt.wantCode || h.sudo != tt.wantSudo || ran != tt.wantRan {
				t.Errorf("code=%d sudo=%d ran=%t, want %d %d %t\nstderr: %s", code, h.sudo, ran, tt.wantCode, tt.wantSudo, tt.wantRan, h.stderr.String())
			}
			if tt.wantErr != "" && !strings.Contains(h.stderr.String(), tt.wantErr) {
				t.Errorf("stderr %q, want %q", h.stderr.String(), tt.wantErr)
			}
		})
	}
}

func TestInstallCancelled(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.steps = func(*system.System) []step.Step {
		return []step.Step{
			fakeStep{info: step.Info{ID: "a", Title: "A"}, run: func(ctx context.Context, _ step.Env) step.Report {
				cancel() // Ctrl-C while A runs
				<-ctx.Done()
				return step.Report{Outcome: step.Failed, Detail: ctx.Err().Error()}
			}},
			fakeStep{info: step.Info{ID: "b", Title: "B"}},
		}
	}
	code := h.install(ctx, Config{IDs: []string{"a", "b"}})
	if code != ExitCancelled {
		t.Errorf("exit = %d, want 130", code)
	}
	out := h.stdout.String()
	if !strings.Contains(out, "✘ A  context canceled") || !strings.Contains(out, "↷ B  skipped: cancelled") {
		t.Errorf("Summary:\n%s", out)
	}
}

func TestInstallCancelledAtSudo(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.sudoErr = context.Canceled
	h.steps = func(*system.System) []step.Step { return []step.Step{fakeStep{info: step.Info{ID: "x"}}} }
	if code := h.install(ctx, Config{IDs: []string{"x"}}); code != ExitCancelled {
		t.Errorf("exit = %d, want 130", code)
	}
}

func TestAddedNotes(t *testing.T) {
	reg := []step.Step{
		fakeStep{info: step.Info{ID: "base", Hidden: true}},
		fakeStep{info: step.Info{ID: "docker", Title: "Docker Engine", Requires: []string{"base"}}},
		fakeStep{info: step.Info{ID: "lazydocker", Title: "lazydocker", Requires: []string{"docker"}}},
	}
	sel, err := step.Resolve(reg, []string{"lazydocker"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"lazydocker requires Docker Engine, so it was added"}
	if got := addedNotes(sel); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTildePath(t *testing.T) {
	for _, tt := range []struct{ path, home, want string }{
		{"/home/me/.cache/jboot/x.log", "/home/me", "~/.cache/jboot/x.log"},
		{"/home/meme/x.log", "/home/me", "/home/meme/x.log"},
		{"", "/home/me", ""},
		{"/x.log", "", "/x.log"},
	} {
		if got := tildePath(tt.path, tt.home); got != tt.want {
			t.Errorf("tildePath(%q, %q) = %q, want %q", tt.path, tt.home, got, tt.want)
		}
	}
}

func TestInstallSummaryJSON(t *testing.T) {
	steps3 := func(*system.System) []step.Step {
		return []step.Step{
			fakeStep{info: step.Info{ID: "base", Title: "Base packages", Hidden: true}, run: func(context.Context, step.Env) step.Report {
				return step.Report{Outcome: step.AlreadyDone}
			}},
			fakeStep{info: step.Info{ID: "docker", Title: "Docker Engine", Requires: []string{"base"}}, run: func(context.Context, step.Env) step.Report {
				return step.Report{Outcome: step.Failed, Detail: "systemd isn't running here, and Docker needs it"}
			}},
			fakeStep{info: step.Info{ID: "lazydocker", Title: "lazydocker", Requires: []string{"docker"}}},
			fakeStep{info: step.Info{ID: "zsh", Title: "zsh", Requires: []string{"base"}}, run: func(context.Context, step.Env) step.Report {
				return step.Report{Outcome: step.Done, Warnings: []string{"w"}, FollowUps: []string{"Open a new terminal"}, Notes: []string{"n"}}
			}},
		}
	}
	tests := []struct {
		name   string
		ids    []string
		dryRun bool
		want   SummaryJSON
	}{
		{"failed and skipped", []string{"zsh", "lazydocker"}, false, SummaryJSON{
			ExitCode: ExitFailed,
			Steps: []StepJSON{
				{ID: "base", Title: "Base packages", Outcome: "already_done"},
				{ID: "docker", Title: "Docker Engine", Outcome: "failed", Detail: "systemd isn't running here, and Docker needs it"},
				{ID: "lazydocker", Title: "lazydocker", Outcome: "skipped", Detail: "requires Docker Engine"},
				{ID: "zsh", Title: "zsh", Outcome: "done", Warnings: []string{"w"}, FollowUps: []string{"Open a new terminal"}, Notes: []string{"n"}},
			},
			FollowUps: []string{"Open a new terminal"},
		}},
		{"dry run, all good", []string{"zsh"}, true, SummaryJSON{
			ExitCode: ExitOK, DryRun: true,
			Steps: []StepJSON{
				{ID: "base", Title: "Base packages", Outcome: "already_done"},
				{ID: "zsh", Title: "zsh", Outcome: "done", Warnings: []string{"w"}, FollowUps: []string{"Open a new terminal"}, Notes: []string{"n"}},
			},
			FollowUps: []string{"Open a new terminal"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.steps = steps3
			path := filepath.Join(t.TempDir(), "summary.json")
			code := h.install(context.Background(), Config{IDs: tt.ids, DryRun: tt.dryRun, SummaryJSON: path})
			if code != tt.want.ExitCode {
				t.Errorf("exit = %d, want %d\nstderr: %s", code, tt.want.ExitCode, h.stderr.String())
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var got SummaryJSON
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatalf("%v\n%s", err, b)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v\n%s", got, tt.want, b)
			}
		})
	}
}

func TestInstallSummaryJSONWriteError(t *testing.T) {
	h := newHarness(t)
	h.steps = func(*system.System) []step.Step { return []step.Step{fakeStep{info: step.Info{ID: "x", Title: "X"}}} }
	path := filepath.Join(t.TempDir(), "missing-dir", "summary.json")
	code := h.install(context.Background(), Config{IDs: []string{"x"}, SummaryJSON: path})
	if code != ExitFailed || !strings.Contains(h.stderr.String(), "can't write the Summary as JSON") {
		t.Errorf("exit = %d, stderr %q; want 1 and the write error", code, h.stderr.String())
	}
}

func TestInstallWithoutSummaryJSONWritesNone(t *testing.T) {
	h := newHarness(t)
	h.steps = func(*system.System) []step.Step { return []step.Step{fakeStep{info: step.Info{ID: "x", Title: "X"}}} }
	if code := h.install(context.Background(), Config{IDs: []string{"x"}, DryRun: true}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	if m, _ := filepath.Glob(filepath.Join(h.facts.Home, "*.json")); len(m) != 0 {
		t.Errorf("unexpected JSON: %v", m)
	}
}

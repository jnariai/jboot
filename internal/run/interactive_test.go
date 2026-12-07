package run

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

// fakeUI records what Install asked of the interface and answers as scripted.
type fakeUI struct {
	choose     []string
	chooseErr  error
	answers    map[string]map[string]string
	askErr     error
	cancelRun  bool // Ctrl-C during the progress view
	items      []ChecklistItem
	questions  []Question
	prechecked bool
	progressed []string
	summary    bool
}

func (f *fakeUI) Precheck(ctx context.Context, check func(context.Context) step.Summary) (step.Summary, error) {
	f.prechecked = true
	return check(ctx), nil
}

func (f *fakeUI) Checklist(_ context.Context, items []ChecklistItem) ([]string, error) {
	f.items = items
	return f.choose, f.chooseErr
}

func (f *fakeUI) Ask(_ context.Context, qs []Question) (map[string]map[string]string, error) {
	f.questions = qs
	return f.answers, f.askErr
}

func (f *fakeUI) Progress(ctx context.Context, sel []step.Info, execute func(context.Context, step.Hooks) step.Summary) (step.Summary, error) {
	for _, i := range sel {
		f.progressed = append(f.progressed, i.ID)
	}
	if f.cancelRun {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return execute(ctx, step.Hooks{}), ErrCancelled
	}
	return execute(ctx, step.Hooks{}), nil
}

func (f *fakeUI) Summary(w io.Writer, sum step.Summary, logPath string) {
	f.summary = true
	PrintSummary(w, sum, logPath, false)
}

// sshLike is a Step with Options whose defaults come from the machine.
type sshLike struct {
	fakeStep
	defaults map[string]string
}

func (s sshLike) Defaults(context.Context) map[string]string { return s.defaults }

// interactiveSteps: hidden base, zsh (bool Options), ssh (string Options with
// machine defaults), docker; each reports outcome[id] (Done by default) and
// records its dry-run flag and Options.
func interactiveSteps(outcome map[string]step.Outcome, runs *[]string, envs map[string]step.Env) func(*system.System) []step.Step {
	mk := func(info step.Info) fakeStep {
		return fakeStep{info: info, run: func(_ context.Context, env step.Env) step.Report {
			mode := "run"
			if env.DryRun {
				mode = "dry"
			}
			*runs = append(*runs, mode+":"+info.ID)
			if !env.DryRun {
				envs[info.ID] = env
			}
			if o, ok := outcome[info.ID]; ok {
				return step.Report{Outcome: o}
			}
			return step.Report{Outcome: step.Done}
		}}
	}
	return func(*system.System) []step.Step {
		return []step.Step{
			mk(step.Info{ID: "base", Title: "Base packages", Hidden: true}),
			mk(step.Info{ID: "zsh", Title: "zsh", Requires: []string{"base"}, Options: []step.Option{
				{Key: "nerd-font", Kind: step.KindBool, Default: "true", Flag: "--zsh-no-nerd-font"},
				{Key: "chsh", Kind: step.KindBool, Default: "true", Flag: "--zsh-no-chsh"},
			}}),
			sshLike{fakeStep: mk(step.Info{ID: "ssh", Title: "SSH key", Requires: []string{"base"}, Options: []step.Option{
				{Key: "email", Kind: step.KindString, Required: true, Flag: "--ssh-email"},
				{Key: "name", Kind: step.KindString, Required: true, Flag: "--ssh-name"},
			}}), defaults: map[string]string{"email": "git@example.com", "name": ""}},
			mk(step.Info{ID: "docker", Title: "Docker Engine", Requires: []string{"base"}}),
			mk(step.Info{ID: "lazydocker", Title: "lazydocker", Requires: []string{"docker"}}),
		}
	}
}

func TestInteractiveFlow(t *testing.T) {
	h := newHarness(t)
	var runs []string
	envs := map[string]step.Env{}
	h.steps = interactiveSteps(map[string]step.Outcome{"zsh": step.AlreadyDone, "base": step.AlreadyDone}, &runs, envs)
	ui := &fakeUI{
		choose:  []string{"ssh", "lazydocker"},
		answers: map[string]map[string]string{"ssh": {"email": "me@example.com", "name": "Me"}},
	}
	code := h.install(context.Background(), Config{UI: ui, Options: opts{"zsh": {"chsh": "false"}}})
	if code != ExitOK {
		t.Fatalf("exit = %d\nstderr: %s", code, h.stderr.String())
	}
	// The pre-check is a dry run of every Step before the checklist.
	wantRuns := []string{"dry:base", "dry:zsh", "dry:ssh", "dry:docker", "dry:lazydocker", "run:base", "run:ssh", "run:docker", "run:lazydocker"}
	if !reflect.DeepEqual(runs, wantRuns) {
		t.Errorf("runs = %v\nwant %v", runs, wantRuns)
	}
	var items []string
	for _, it := range ui.items {
		items = append(items, it.Info.ID+map[bool]string{true: " (already set up)"}[it.AlreadySetUp])
	}
	if want := []string{"zsh (already set up)", "ssh", "docker", "lazydocker"}; !reflect.DeepEqual(items, want) {
		t.Errorf("checklist = %v, want %v", items, want)
	}
	if !strings.Contains(h.stdout.String(), "note: lazydocker requires Docker Engine, so it was added") {
		t.Errorf("no Requires note:\n%s", h.stdout.String())
	}
	// Only the selected Steps' Options are asked, prefilled with the
	// machine's defaults.
	var qs []string
	for _, q := range ui.questions {
		qs = append(qs, q.StepID+"."+q.Option.Key+"="+q.Value)
	}
	if want := []string{"ssh.email=git@example.com", "ssh.name="}; !reflect.DeepEqual(qs, want) {
		t.Errorf("questions = %v, want %v", qs, want)
	}
	if got := envs["ssh"].Options; !reflect.DeepEqual(got, map[string]string{"email": "me@example.com", "name": "Me"}) {
		t.Errorf("ssh options = %v", got)
	}
	if !reflect.DeepEqual(ui.progressed, []string{"base", "ssh", "docker", "lazydocker"}) || !ui.summary {
		t.Errorf("progress = %v, summary = %t", ui.progressed, ui.summary)
	}
	if h.sudo != 1 {
		t.Errorf("sudo = %d, want 1", h.sudo)
	}
	if len(h.logs()) != 1 {
		t.Errorf("logs = %v", h.logs())
	}
}

func TestInteractiveOptionsSetByFlagsAreNotAsked(t *testing.T) {
	h := newHarness(t)
	var runs []string
	envs := map[string]step.Env{}
	h.steps = interactiveSteps(nil, &runs, envs)
	ui := &fakeUI{answers: map[string]map[string]string{"zsh": {"nerd-font": "false"}}}
	code := h.install(context.Background(), Config{UI: ui, IDs: []string{"zsh"}, Options: opts{"zsh": {"chsh": "false"}}})
	if code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	if ui.prechecked || ui.items != nil {
		t.Error("named Steps need no pre-check or checklist")
	}
	if len(ui.questions) != 1 || ui.questions[0].Option.Key != "nerd-font" || ui.questions[0].Value != "true" {
		t.Errorf("questions = %+v", ui.questions)
	}
	if got := envs["zsh"].Options; !reflect.DeepEqual(got, map[string]string{"nerd-font": "false", "chsh": "false"}) {
		t.Errorf("zsh options = %v", got)
	}
}

func TestInteractiveSudo(t *testing.T) {
	all := map[string]step.Outcome{"base": step.AlreadyDone, "zsh": step.AlreadyDone, "ssh": step.AlreadyDone, "docker": step.AlreadyDone, "lazydocker": step.AlreadyDone}
	tests := []struct {
		name     string
		outcome  map[string]step.Outcome
		choose   []string
		answers  map[string]map[string]string
		wantSudo int
	}{
		{"every selected Step Already Done", all, []string{"zsh"}, nil, 0},
		{"a selected Step would change", map[string]step.Outcome{"base": step.AlreadyDone, "zsh": step.Done}, []string{"zsh"}, nil, 1},
		{"base would change", map[string]step.Outcome{"zsh": step.AlreadyDone}, []string{"zsh"}, nil, 1},
		{"answers differ from the pre-check", all, []string{"zsh"}, map[string]map[string]string{"zsh": {"chsh": "false"}}, 1},
		{"same answers as the pre-check", all, []string{"zsh"}, map[string]map[string]string{"zsh": {"chsh": "true"}}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			var runs []string
			h.steps = interactiveSteps(tt.outcome, &runs, map[string]step.Env{})
			ui := &fakeUI{choose: tt.choose, answers: tt.answers}
			h.install(context.Background(), Config{UI: ui})
			if h.sudo != tt.wantSudo {
				t.Errorf("sudo = %d, want %d", h.sudo, tt.wantSudo)
			}
		})
	}
}

func TestInteractiveCancelled(t *testing.T) {
	tests := []struct {
		name string
		ui   *fakeUI
		// wantLog: a log exists only once the Run started executing.
		wantLog bool
	}{
		{"at the checklist", &fakeUI{chooseErr: ErrCancelled}, false},
		{"at the questions", &fakeUI{choose: []string{"zsh"}, askErr: ErrCancelled}, false},
		{"during progress", &fakeUI{choose: []string{"zsh"}, cancelRun: true}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			var runs []string
			h.steps = interactiveSteps(nil, &runs, map[string]step.Env{})
			if code := h.install(context.Background(), Config{UI: tt.ui}); code != ExitCancelled {
				t.Errorf("exit = %d, want 130", code)
			}
			if got := len(h.logs()) == 1; got != tt.wantLog {
				t.Errorf("log written = %t, want %t", got, tt.wantLog)
			}
			if tt.wantLog && !tt.ui.summary {
				t.Error("a cancelled Run still shows the Summary")
			}
		})
	}
}

func TestInteractiveNothingTicked(t *testing.T) {
	h := newHarness(t)
	var runs []string
	h.steps = interactiveSteps(nil, &runs, map[string]step.Env{})
	code := h.install(context.Background(), Config{UI: &fakeUI{}})
	if code != ExitOK || h.sudo != 0 || len(h.logs()) != 0 {
		t.Errorf("exit = %d, sudo = %d, logs = %v", code, h.sudo, h.logs())
	}
	for _, r := range runs {
		if !strings.HasPrefix(r, "dry:") {
			t.Errorf("%s ran although nothing was ticked", r)
		}
	}
	if !strings.Contains(h.stdout.String(), "nothing to do") {
		t.Errorf("stdout: %s", h.stdout.String())
	}
}

func TestOptionValuesWithMachineDefaults(t *testing.T) {
	var runs []string
	reg := interactiveSteps(nil, &runs, map[string]step.Env{})(nil)
	got := optionValues(context.Background(), reg, opts{"ssh": {"name": "Flag"}, "zsh": {"bogus": "x"}})
	want := map[string]map[string]string{
		"zsh": {"nerd-font": "true", "chsh": "true"},
		"ssh": {"email": "git@example.com", "name": "Flag"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

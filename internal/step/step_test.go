package step

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type fake struct {
	info Info
	run  func(context.Context, Env) Report
	ran  *int
}

func (f fake) Info() Info { return f.info }
func (f fake) Run(ctx context.Context, env Env) Report {
	if f.ran != nil {
		*f.ran++
	}
	if f.run != nil {
		return f.run(ctx, env)
	}
	return Report{Outcome: Done}
}

func mk(id string, requires ...string) fake {
	return fake{info: Info{ID: id, Title: id + "-title", Requires: requires}}
}

// registry mirrors the real shape: hidden base first, lazydocker requires docker.
func registry() []Step {
	base := mk("base")
	base.info.Hidden = true
	return []Step{base, mk("zsh", "base"), mk("ssh", "base"), mk("docker", "base"), mk("lazydocker", "docker"), mk("lazygit", "base")}
}

func ids(steps []Step) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Info().ID)
	}
	return out
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name      string
		chosen    []string
		wantOrder []string
		wantAdded []string
	}{
		{"nothing chosen still runs base", nil, []string{"base"}, nil},
		{"base comes first", []string{"zsh"}, []string{"base", "zsh"}, nil},
		{"requires pulls in docker", []string{"lazydocker"}, []string{"base", "docker", "lazydocker"}, []string{"docker"}},
		{"registry order, not chosen order", []string{"lazygit", "zsh"}, []string{"base", "zsh", "lazygit"}, nil},
		{"duplicates collapse", []string{"docker", "lazydocker", "docker"}, []string{"base", "docker", "lazydocker"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sel, err := Resolve(registry(), tt.chosen)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(sel.Steps); !reflect.DeepEqual(got, tt.wantOrder) {
				t.Errorf("order = %v, want %v", got, tt.wantOrder)
			}
			var added []string
			for _, a := range sel.Added {
				added = append(added, a.ID)
			}
			if !reflect.DeepEqual(added, tt.wantAdded) {
				t.Errorf("added = %v, want %v", added, tt.wantAdded)
			}
		})
	}
}

func TestResolveRequiredStepLaterInRegistry(t *testing.T) {
	reg := []Step{mk("a", "b"), mk("b")}
	sel, err := Resolve(reg, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(sel.Steps); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Errorf("order = %v, want [b a]", got)
	}
}

func TestResolveErrors(t *testing.T) {
	var unknown UnknownStepError
	if _, err := Resolve(registry(), []string{"nope"}); !errors.As(err, &unknown) || unknown.ID != "nope" {
		t.Errorf("unknown chosen: err = %v", err)
	}
	if _, err := Resolve([]Step{mk("a", "ghost")}, []string{"a"}); !errors.As(err, &unknown) || unknown.ID != "ghost" {
		t.Errorf("unknown required: err = %v", err)
	}
	if _, err := Resolve([]Step{mk("a", "b"), mk("b", "a")}, []string{"a"}); err == nil {
		t.Error("cycle: want error")
	}
}

func TestExecuteSkipsDependentsOfFailed(t *testing.T) {
	var lazyRan, gitRan int
	docker := mk("docker", "base")
	docker.run = func(context.Context, Env) Report { return Report{Outcome: Failed, Detail: "boom"} }
	lazy := mk("lazydocker", "docker")
	lazy.ran = &lazyRan
	git := mk("lazygit", "base")
	git.ran = &gitRan
	base := mk("base")
	base.info.Hidden = true
	base.run = func(context.Context, Env) Report { return Report{Outcome: AlreadyDone} }

	sel, err := Resolve([]Step{base, docker, lazy, git}, []string{"lazydocker", "lazygit"})
	if err != nil {
		t.Fatal(err)
	}
	sum := Execute(context.Background(), sel, false, nil, Hooks{})

	want := map[string]Outcome{"base": AlreadyDone, "docker": Failed, "lazydocker": Skipped, "lazygit": Done}
	for _, r := range sum.Results {
		if r.Report.Outcome != want[r.Info.ID] {
			t.Errorf("%s = %v, want %v", r.Info.ID, r.Report.Outcome, want[r.Info.ID])
		}
	}
	if lazyRan != 0 {
		t.Error("lazydocker ran despite docker failing")
	}
	if gitRan != 1 {
		t.Error("lazygit should still run")
	}
	if !sum.AnyFailed() {
		t.Error("AnyFailed = false")
	}
	if d := sum.Results[2].Report.Detail; d != "requires docker-title" {
		t.Errorf("skip detail = %q", d)
	}
}

func TestExecuteSkippedPropagatesTransitively(t *testing.T) {
	a := mk("a")
	a.run = func(context.Context, Env) Report { return Report{Outcome: Failed} }
	sel, _ := Resolve([]Step{a, mk("b", "a"), mk("c", "b")}, []string{"c"})
	sum := Execute(context.Background(), sel, false, nil, Hooks{})
	if got := sum.Results[2].Report.Outcome; got != Skipped {
		t.Errorf("c = %v, want skipped", got)
	}
}

func TestExecutePanicAndBadOutcomeBecomeFailed(t *testing.T) {
	p := mk("p")
	p.run = func(context.Context, Env) Report { panic("kaboom") }
	z := mk("z")
	z.run = func(context.Context, Env) Report { return Report{Outcome: Skipped} }
	sel, _ := Resolve([]Step{p, z, mk("after")}, []string{"p", "z", "after"})
	sum := Execute(context.Background(), sel, false, nil, Hooks{})
	for i, want := range []Outcome{Failed, Failed, Done} {
		if got := sum.Results[i].Report.Outcome; got != want {
			t.Errorf("result %d = %v, want %v", i, got, want)
		}
	}
}

func TestExecuteCancelledSkipsRest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	first := mk("first")
	first.run = func(context.Context, Env) Report { cancel(); return Report{Outcome: Failed} }
	var ran int
	second := mk("second")
	second.ran = &ran
	sel, _ := Resolve([]Step{first, second}, []string{"first", "second"})
	sum := Execute(ctx, sel, false, nil, Hooks{})
	if ran != 0 || sum.Results[1].Report.Outcome != Skipped || sum.Results[1].Report.Detail != "cancelled" {
		t.Errorf("second: ran=%d report=%+v", ran, sum.Results[1].Report)
	}
}

func TestExecutePassesEnvAndHooks(t *testing.T) {
	s := mk("zsh")
	s.run = func(_ context.Context, env Env) Report {
		if !env.DryRun || env.Options["chsh"] != "false" {
			t.Errorf("env = %+v", env)
		}
		env.Stage("cloning")
		return Report{Outcome: Done}
	}
	var stages []string
	var started, finished int
	sel, _ := Resolve([]Step{s}, []string{"zsh"})
	Execute(context.Background(), sel, true, map[string]map[string]string{"zsh": {"chsh": "false"}}, Hooks{
		Started:  func(Info) { started++ },
		Stage:    func(i Info, m string) { stages = append(stages, i.ID+":"+m) },
		Finished: func(Result) { finished++ },
	})
	if started != 1 || finished != 1 || !reflect.DeepEqual(stages, []string{"zsh:cloning"}) {
		t.Errorf("started=%d finished=%d stages=%v", started, finished, stages)
	}
}

func TestExecuteNilStageHookIsSafe(t *testing.T) {
	s := mk("x")
	s.run = func(_ context.Context, env Env) Report { env.Stage("hi"); return Report{Outcome: Done} }
	sel, _ := Resolve([]Step{s}, []string{"x"})
	Execute(context.Background(), sel, false, nil, Hooks{})
}

func TestSummaryFollowUpsDeduplicated(t *testing.T) {
	sum := Summary{Results: []Result{
		{Report: Report{FollowUps: []string{"Open a new terminal", "Paste your key"}}},
		{Report: Report{FollowUps: []string{"Open a new terminal ", "Run wsl --shutdown"}}},
	}}
	want := []string{"Open a new terminal", "Paste your key", "Run wsl --shutdown"}
	if got := sum.FollowUps(); !reflect.DeepEqual(got, want) {
		t.Errorf("FollowUps = %v, want %v", got, want)
	}
}

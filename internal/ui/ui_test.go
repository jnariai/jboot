package ui

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/jnariai/jboot/internal/run"
	"github.com/jnariai/jboot/internal/step"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// plain are the styles with colours off.
func plain() styles {
	r := lipgloss.NewRenderer(&bytes.Buffer{})
	r.SetColorProfile(termenv.Ascii)
	return newStyles(r)
}

func colored() styles {
	r := lipgloss.NewRenderer(&bytes.Buffer{})
	r.SetColorProfile(termenv.ANSI)
	return newStyles(r)
}

func res(title string, rep step.Report) step.Result {
	return step.Result{Info: step.Info{ID: strings.ToLower(title), Title: title}, Report: rep}
}

// exampleSummary is a typical Summary, with every outcome and a Warning.
func exampleSummary() step.Summary {
	return step.Summary{Results: []step.Result{
		res("Base packages", step.Report{Outcome: step.Done}),
		res("zsh", step.Report{Outcome: step.Done,
			Warnings:  []string{"couldn't change the Default shell; run: chsh -s /usr/bin/zsh"},
			FollowUps: []string{"Open a new terminal to start using zsh"}}),
		res("SSH key", step.Report{Outcome: step.AlreadyDone, Notes: []string{"ssh-ed25519 AAAAC3Nz me@example.com"},
			FollowUps: []string{"Paste your SSH key at https://github.com/settings/ssh/new (it's on your clipboard)"}}),
		res("Docker Engine", step.Report{Outcome: step.Failed,
			FollowUps: []string{"Run `wsl --shutdown` in Windows, then run jboot again to finish Docker", "Open a new terminal to start using zsh"}}),
		res("lazydocker", step.Report{Outcome: step.Skipped, Detail: "requires Docker Engine"}),
		res("lazygit", step.Report{Outcome: step.Done}),
	}}
}

func TestSummaryGolden(t *testing.T) {
	const logPath = "~/.cache/jboot/run-20261207-101500.log"
	got := renderSummary(plain(), exampleSummary(), logPath)
	golden := filepath.Join("testdata", "summary.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "\x1b[") {
		t.Error("colour codes with colours off")
	}
	// Without colours the interface and plain mode print the same Summary.
	var b bytes.Buffer
	run.PrintSummary(&b, exampleSummary(), logPath, false)
	if got != b.String() {
		t.Errorf("differs from plain mode:\n%s\nplain:\n%s", got, b.String())
	}
}

func TestSummaryColored(t *testing.T) {
	got := renderSummary(colored(), exampleSummary(), "x.log")
	if !strings.Contains(got, "\x1b[") {
		t.Errorf("no colour codes in %q", got)
	}
}

func TestSummaryWriter(t *testing.T) {
	var b bytes.Buffer
	New(nil, &b, false).Summary(&b, exampleSummary(), "")
	if !strings.Contains(b.String(), " ✘ Docker Engine\n") || strings.Contains(b.String(), "\x1b[") {
		t.Errorf("got:\n%s", b.String())
	}
}

func info(id string) step.Info { return step.Info{ID: id, Title: id + "-title"} }

// boxLines are the lines inside a box (or every line, if there is none),
// without the frame.
func boxLines(view string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(view, "\n"), "\n") {
		if strings.HasPrefix(l, " │ ") {
			out = append(out, strings.TrimRight(strings.TrimSuffix(strings.TrimPrefix(l, " │ "), " │"), " "))
		}
	}
	return out
}

func TestProgressUpdates(t *testing.T) {
	cancels := 0
	p := newProgress(plain(), "", []step.Info{info("base"), info("zsh"), info("docker"), info("lazydocker")}, func() { cancels++ })
	send := func(msgs ...tea.Msg) {
		for _, m := range msgs {
			p.Update(m)
		}
	}
	frame := p.spin.View()

	if got, want := boxLines(p.View()), []string{"· base-title", "· zsh-title", "· docker-title", "· lazydocker-title"}; !reflect.DeepEqual(got, want) {
		t.Errorf("before start:\n got %q\nwant %q", got, want)
	}
	if !strings.Contains(p.View(), "┌ Setting up your machine ─") || !strings.Contains(p.View(), " 0/4 ┘") {
		t.Errorf("frame:\n%s", p.View())
	}

	send(startedMsg(info("base")), finishedMsg(step.Result{Info: info("base"), Report: step.Report{Outcome: step.AlreadyDone}}),
		startedMsg(info("zsh")), stageMsg{"zsh", "cloning zsh-completions"}, stageMsg{"zsh", "cloning zsh-autosuggestions"})
	want := []string{"↺ base-title", frame + " zsh-title", "  cloning zsh-autosuggestions", "· docker-title", "· lazydocker-title"}
	if got := boxLines(p.View()); !reflect.DeepEqual(got, want) {
		t.Errorf("zsh running:\n got %q\nwant %q", got, want)
	}
	if !strings.Contains(p.View(), " 1/4 ┘") {
		t.Errorf("count:\n%s", p.View())
	}

	send(finishedMsg(step.Result{Info: info("zsh"), Report: step.Report{Outcome: step.Done}}),
		startedMsg(info("docker")),
		finishedMsg(step.Result{Info: info("docker"), Report: step.Report{Outcome: step.Failed}}),
		finishedMsg(step.Result{Info: info("lazydocker"), Report: step.Report{Outcome: step.Skipped}}))
	want = []string{"↺ base-title", "✔ zsh-title", "✘ docker-title", "↷ lazydocker-title"}
	if got := boxLines(p.View()); !reflect.DeepEqual(got, want) {
		t.Errorf("all finished:\n got %q\nwant %q", got, want)
	}

	// Ctrl-C cancels once and says so; the model waits for the work.
	send(tea.KeyMsg{Type: tea.KeyCtrlC}, tea.KeyMsg{Type: tea.KeyCtrlC})
	if cancels != 1 || !strings.Contains(p.View(), "cancelling…") {
		t.Errorf("cancels = %d, view:\n%s", cancels, p.View())
	}

	_, cmd := p.Update(workDoneMsg{})
	if cmd == nil || cmd() != tea.Quit() {
		t.Error("work done should quit")
	}
	if p.View() != "" {
		t.Errorf("view after the work is done = %q, want empty (the Summary replaces it)", p.View())
	}
}

func TestPrecheckView(t *testing.T) {
	p := newProgress(plain(), "Checking your machine…", nil, func() {})
	if got, want := p.View(), " "+p.spin.View()+" Checking your machine…\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestProgressSpinnerTicks(t *testing.T) {
	p := newProgress(plain(), "x", nil, func() {})
	before := p.spin.View()
	_, cmd := p.Update(p.spin.Tick())
	if cmd == nil || p.spin.View() == before {
		t.Errorf("tick: cmd=%v frame %q → %q", cmd, before, p.spin.View())
	}
}

// background is driven through a real tea.Program on fake input/output.
func TestBackgroundRunsWorkAndForwardsHooks(t *testing.T) {
	u := New(strings.NewReader(""), &bytes.Buffer{}, false)
	sel := []step.Info{info("a")}
	sum, err := u.Progress(context.Background(), sel, func(ctx context.Context, h step.Hooks) step.Summary {
		h.Started(sel[0])
		h.Stage(sel[0], "doing")
		r := step.Result{Info: sel[0], Report: step.Report{Outcome: step.Done}}
		h.Finished(r)
		return step.Summary{Results: []step.Result{r}}
	})
	if err != nil || len(sum.Results) != 1 {
		t.Errorf("sum=%+v err=%v", sum, err)
	}
}

func TestBackgroundCancelledContext(t *testing.T) {
	u := New(strings.NewReader(""), &bytes.Buffer{}, false)
	ctx, cancel := context.WithCancel(context.Background())
	var workSawCancel bool
	_, err := u.Precheck(ctx, func(ctx context.Context) step.Summary {
		cancel()
		<-ctx.Done()
		workSawCancel = true
		return step.Summary{}
	})
	if err != run.ErrCancelled || !workSawCancel {
		t.Errorf("err = %v, work saw cancel = %t", err, workSawCancel)
	}
}

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func press(m tea.Model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		_, cmd = m.Update(key(k))
	}
	return cmd
}

func checklistItems() []run.ChecklistItem {
	return []run.ChecklistItem{
		{Info: step.Info{ID: "zsh", Title: "zsh", Description: "shell"}, AlreadySetUp: true},
		{Info: step.Info{ID: "docker", Title: "Docker Engine", Description: "containers"}},
		{Info: step.Info{ID: "lazygit", Title: "lazygit", Description: "git UI"}},
	}
}

func TestChecklistView(t *testing.T) {
	m := newChecklist(plain(), checklistItems())
	press(m, "space")
	want := []string{
		"› ◼ zsh            already set up · shell",
		"  ◻ Docker Engine  containers",
		"  ◻ lazygit        git UI",
	}
	if got := boxLines(m.View()); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	v := m.View()
	if !strings.HasPrefix(v, " ┌ What should jboot set up? ─") || !strings.Contains(v, " 1 selected ┘") || !strings.Contains(v, "space select") {
		t.Errorf("frame:\n%s", v)
	}
	for _, l := range strings.Split(strings.TrimRight(v, "\n"), "\n") {
		if w := lipgloss.Width(l); strings.HasPrefix(l, " ┌") && w != boxWidth(0)+1 {
			t.Errorf("box line %q is %d wide, want %d", l, w, boxWidth(0)+1)
		}
	}
}

func TestChecklistChoose(t *testing.T) {
	m := newChecklist(plain(), checklistItems())
	cmd := press(m, "down", "space", "down", "space", "j", "x", "x", "enter")
	if got, want := m.ids(), []string{"docker", "lazygit"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ids = %v, want %v", got, want)
	}
	if m.done() != submitted || cmd == nil || cmd() != tea.Quit() {
		t.Errorf("state = %v, cmd = %v", m.done(), cmd)
	}
	// Answered, it collapses to a gray box with the titles.
	if got := boxLines(m.View()); !reflect.DeepEqual(got, []string{"Docker Engine, lazygit"}) {
		t.Errorf("answered view = %q", got)
	}

	m = newChecklist(plain(), checklistItems())
	press(m, "a")
	if len(m.ids()) != 3 {
		t.Errorf("a ticks all: %v", m.ids())
	}
	press(m, "a")
	if len(m.ids()) != 0 {
		t.Errorf("a again unticks all: %v", m.ids())
	}
	press(m, "enter")
	if got := boxLines(m.View()); !reflect.DeepEqual(got, []string{"Nothing"}) {
		t.Errorf("nothing ticked: %q", got)
	}
}

func groupedItems() []run.ChecklistItem {
	return []run.ChecklistItem{
		{Info: step.Info{ID: "zsh", Title: "zsh", Group: "Shell", Description: "shell", Requires: []string{"base"}}},
		{Info: step.Info{ID: "git", Title: "git", Group: "Git", Description: "vcs"}},
		{Info: step.Info{ID: "docker", Title: "Docker Engine", Group: "Docker", Description: "containers"}, AlreadySetUp: true},
		{Info: step.Info{ID: "lazydocker", Title: "lazydocker", Group: "Docker", Description: "docker UI", Requires: []string{"docker"}}},
		{Info: step.Info{ID: "lazysail", Title: "lazysail", Group: "Docker", Description: "sail UI", Requires: []string{"lazydocker"}}},
	}
}

func TestChecklistGroupsAndRequired(t *testing.T) {
	m := newChecklist(plain(), groupedItems())
	m.Update(tea.WindowSizeMsg{Width: 100})
	// Headings are skipped by the cursor: four downs land on lazysail.
	press(m, "down", "down", "down", "down", "space")
	want := []string{
		"Shell",
		"  ◻ zsh            shell",
		"",
		"Git",
		"  ◻ git            vcs",
		"",
		"Docker",
		"  ◼ Docker Engine  required by lazysail · already set up · containe…",
		"  ◼ lazydocker     required by lazysail · docker UI",
		"› ◼ lazysail       sail UI",
	}
	if got := boxLines(m.View()); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if !strings.Contains(m.View(), " 1 selected · 2 required ┘") {
		t.Errorf("footer:\n%s", m.View())
	}
	// Ticking a required Step makes it chosen, no longer "required by".
	press(m, "up", "space")
	if got := boxLines(m.View())[7]; !strings.HasPrefix(got, "  ◼ Docker Engine  required by lazydocker · already set up") {
		t.Errorf("Docker Engine line = %q", got)
	}
	press(m, "g")
	if m.cursor != 0 {
		t.Errorf("g: cursor = %d", m.cursor)
	}
	press(m, "G")
	if m.cursor != 4 {
		t.Errorf("G: cursor = %d", m.cursor)
	}
	press(m, "enter")
	if got := boxLines(m.View()); !reflect.DeepEqual(got, []string{"lazydocker, lazysail (+ Docker Engine)"}) {
		t.Errorf("answered view = %q", got)
	}
	if got := m.ids(); !reflect.DeepEqual(got, []string{"lazydocker", "lazysail"}) {
		t.Errorf("ids = %v; required Steps are left to Resolve", got)
	}
}

func TestChecklistCancel(t *testing.T) {
	m := newChecklist(plain(), checklistItems())
	if cmd := press(m, "esc"); m.done() != cancelled || cmd() != tea.Quit() || !strings.Contains(m.View(), "Cancelled.") {
		t.Errorf("state %v, view:\n%s", m.done(), m.View())
	}
}

func questions() []run.Question {
	return []run.Question{
		{StepID: "zsh", StepTitle: "zsh", Option: step.Option{Key: "nerd-font", Question: "Nerd Font?", Kind: step.KindBool}, Value: "true"},
		{StepID: "zsh", StepTitle: "zsh", Option: step.Option{Key: "chsh", Question: "Change shell?", Kind: step.KindBool}, Value: "false"},
		{StepID: "ssh", StepTitle: "SSH key", Option: step.Option{Key: "email", Question: "Email?", Kind: step.KindString, Required: true}, Value: " me@example.com "},
	}
}

func TestAskPrefilled(t *testing.T) {
	m := newAsk(plain(), questions())
	cmd := press(m, "enter", "enter", "enter")
	want := map[string]map[string]string{
		"zsh": {"nerd-font": "true", "chsh": "false"},
		"ssh": {"email": "me@example.com"},
	}
	if got := m.answers(); !reflect.DeepEqual(got, want) {
		t.Errorf("answers = %v, want the prefilled values %v", got, want)
	}
	if m.done() != submitted || cmd == nil || cmd() != tea.Quit() {
		t.Errorf("state = %v", m.done())
	}
	v := m.View()
	for _, s := range []string{"┌ Nerd Font? ─", "│ Yes ", "│ No ", "│ me@example.com ", " zsh ┘", " SSH key ┘"} {
		if !strings.Contains(v, s) {
			t.Errorf("answered view lacks %q:\n%s", s, v)
		}
	}
}

func TestAskEdits(t *testing.T) {
	m := newAsk(plain(), questions())
	press(m, "n", "enter", "y", "enter", "left")
	if got := boxLines(m.View()); got[len(got)-1] != " me@example.com|" {
		t.Errorf("cursor one left of the end: %q", got)
	}
	press(m, "ctrl+u", "a", "space", "b", "left", "left", "backspace", "x")
	// The cursor was at the start after ctrl+u; typing "a b", moving left
	// twice and deleting "a" leaves "x b" with the cursor after x.
	press(m, "enter")
	want := map[string]map[string]string{
		"zsh": {"nerd-font": "false", "chsh": "true"},
		"ssh": {"email": "x b"},
	}
	if got := m.answers(); !reflect.DeepEqual(got, want) {
		t.Errorf("answers = %v, want %v", got, want)
	}
}

func TestAskRequired(t *testing.T) {
	qs := questions()[2:]
	qs[0].Value = ""
	m := newAsk(plain(), qs)
	if cmd := press(m, "space", "enter"); cmd != nil || m.done() != active || !strings.Contains(m.View(), "⚠ this can't be empty") {
		t.Errorf("empty required answer accepted; view:\n%s", m.View())
	}
	press(m, "z")
	if strings.Contains(m.View(), "⚠") {
		t.Errorf("error stays after typing:\n%s", m.View())
	}
	press(m, "enter")
	if m.done() != submitted || m.answers()["ssh"]["email"] != "z" {
		t.Errorf("state %v answers %v", m.done(), m.answers())
	}
}

func TestAskCancel(t *testing.T) {
	m := newAsk(plain(), questions())
	press(m, "enter", "esc")
	if m.done() != cancelled || !strings.Contains(m.View(), "Cancelled.") {
		t.Errorf("state %v, view:\n%s", m.done(), m.View())
	}
}

func TestAskNoQuestions(t *testing.T) {
	m := newAsk(plain(), nil)
	if m.done() != submitted || m.Init() == nil || len(m.answers()) != 0 {
		t.Errorf("state %v", m.done())
	}
}

// The prompts run through a real tea.Program on fake input.
func TestChecklistProgram(t *testing.T) {
	var out bytes.Buffer
	u := New(strings.NewReader("j \r"), &out, false)
	ids, err := u.Checklist(context.Background(), checklistItems())
	if err != nil || !reflect.DeepEqual(ids, []string{"docker"}) {
		t.Errorf("ids = %v, err = %v", ids, err)
	}
	if !strings.Contains(out.String(), "Docker Engine") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestAskProgramCancelled(t *testing.T) {
	u := New(strings.NewReader("\x1b"), &bytes.Buffer{}, false)
	if _, err := u.Ask(context.Background(), questions()); err != run.ErrCancelled {
		t.Errorf("err = %v, want ErrCancelled", err)
	}
}

func TestRequired(t *testing.T) {
	for _, tt := range []struct {
		in    string
		valid bool
	}{{"", false}, {"  ", false}, {"me@example.com", true}} {
		if got := required(tt.in) == nil; got != tt.valid {
			t.Errorf("required(%q) valid = %t, want %t", tt.in, got, tt.valid)
		}
	}
}

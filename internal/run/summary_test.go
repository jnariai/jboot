package run

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/step"
)

func res(title string, rep step.Report) step.Result {
	return step.Result{Info: step.Info{Title: title}, Report: rep}
}

func TestPrintSummary(t *testing.T) {
	sum := step.Summary{Results: []step.Result{
		res("Base packages", step.Report{Outcome: step.Done}),
		res("zsh", step.Report{Outcome: step.Done,
			Warnings:  []string{"couldn't change the Default shell; run: chsh -s /usr/bin/zsh"},
			FollowUps: []string{"Open a new terminal to start using zsh"}}),
		res("SSH key", step.Report{Outcome: step.AlreadyDone, Notes: []string{"ssh-ed25519 AAAA me@example.com"},
			FollowUps: []string{"Paste your SSH key at https://github.com/settings/ssh/new"}}),
		res("Docker Engine", step.Report{Outcome: step.Failed, Detail: "systemd is off",
			FollowUps: []string{"Open a new terminal to start using zsh"}}),
		res("lazydocker", step.Report{Outcome: step.Skipped, Detail: "requires Docker Engine"}),
		res("lazygit", step.Report{Outcome: step.Failed}),
	}}
	var b bytes.Buffer
	PrintSummary(&b, sum, "~/.cache/jboot/run-1.log", false)
	want := `
 ✔ Base packages
 ✔ zsh
     ⚠ couldn't change the Default shell; run: chsh -s /usr/bin/zsh
 ↺ SSH key        already done
     ssh-ed25519 AAAA me@example.com
 ✘ Docker Engine  systemd is off; see ~/.cache/jboot/run-1.log
 ↷ lazydocker     skipped: requires Docker Engine
 ✘ lazygit        see ~/.cache/jboot/run-1.log

 Follow-ups
  • Open a new terminal to start using zsh
  • Paste your SSH key at https://github.com/settings/ssh/new
`
	if got := b.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrintSummaryDryRunAndColor(t *testing.T) {
	sum := step.Summary{Results: []step.Result{
		res("zsh", step.Report{Outcome: step.Done, Detail: "would change (dry run)"}),
		res("lazygit", step.Report{Outcome: step.Failed, Detail: "not implemented yet"}),
	}}
	var plain, colored bytes.Buffer
	PrintSummary(&plain, sum, "", false)
	PrintSummary(&colored, sum, "", true)
	want := "\n ✔ zsh      would change (dry run)\n ✘ lazygit  not implemented yet\n"
	if plain.String() != want {
		t.Errorf("got %q, want %q", plain.String(), want)
	}
	if strings.Contains(plain.String(), "\x1b[") {
		t.Error("colour codes without colour")
	}
	if !strings.Contains(colored.String(), "\x1b[31m✘\x1b[0m") {
		t.Errorf("no red ✘ in %q", colored.String())
	}
}

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jnariai/jboot/internal/run"
	"github.com/jnariai/jboot/internal/steps"
)

// everything is the CI Selection.
var everything = []string{"install", "zsh", "ssh", "lazygit", "lazydocker", "--yes", "--ssh-email", "ci@example.com", "--ssh-name", "CI"}

var plugins = []string{"zsh-autosuggestions", "zsh-syntax-highlighting", "zsh-completions"}

// TestE2E runs on a fresh container, in order: a dry run, run 1 and run 2 of
// the CI Selection in /root, another dry run, then the extra zsh cases, each
// in a fresh $HOME.
func TestE2E(t *testing.T) {
	bin := setup(t)
	home := "/root"

	t.Run("dry run on a fresh machine changes nothing", func(t *testing.T) {
		dryRunChangesNothing(t, bin, home)
	})

	ok := t.Run("run 1", func(t *testing.T) {
		r := jboot(t, bin, home, everything...)
		r.wantExit(t, run.ExitFailed)
		r.wantOutcomes(t, map[string]string{
			"zsh": "done", "ssh": "done", "lazygit": "done",
			"docker": "failed", "lazydocker": "skipped",
		})
		if zshrc := readFile(t, filepath.Join(home, ".zshrc")); zshrc != steps.ManagedConfig {
			t.Errorf("~/.zshrc is not the Managed config:\n%s", zshrc)
		}
		if b := backups(t, home); len(b) != 0 {
			t.Errorf("a fresh install made Backups: %v", b)
		}
		for _, p := range plugins {
			wantDir(t, filepath.Join(home, ".oh-my-zsh", "custom", "plugins", p))
		}
		wantExecutable(t, filepath.Join(home, ".local", "bin", "starship"))
		wantExecutable(t, filepath.Join(home, ".local", "bin", "lazygit"))
		wantFile(t, filepath.Join(home, ".ssh", "id_ed25519"))
		wantFile(t, filepath.Join(home, ".ssh", "id_ed25519.pub"))
		for key, want := range map[string]string{"user.email": "ci@example.com", "user.name": "CI"} {
			if got := output(t, home, "git", "config", "--global", "--get", key); got != want {
				t.Errorf("git %s = %q, want %q", key, got, want)
			}
		}

		cmd := exec.Command("zsh", "-i", "-c", "exit")
		cmd.Env = withEnv(os.Environ(), []string{"HOME=" + home, "TERM=xterm"}, "ZSH_CUSTOM")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil || stderr.Len() != 0 {
			t.Errorf("zsh -i -c exit: %v, stderr:\n%s", err, stderr.String())
		}
	})
	if !ok {
		t.Fatal("run 1 failed, so run 2 can't be checked")
	}

	t.Run("run 2", func(t *testing.T) {
		before := backups(t, home)
		r := jboot(t, bin, home, everything...)
		r.wantExit(t, run.ExitFailed)
		r.wantOutcomes(t, map[string]string{
			"base": "already_done", "zsh": "already_done", "ssh": "already_done", "lazygit": "already_done",
			"docker": "failed", "lazydocker": "skipped",
		})
		if after := backups(t, home); len(after) != len(before) {
			t.Errorf("run 2 made a Backup: before %v, after %v", before, after)
		}
	})

	t.Run("dry run after setup changes nothing", func(t *testing.T) {
		dryRunChangesNothing(t, bin, home)
	})

	t.Run("a different ~/.zshrc gets exactly one Backup", func(t *testing.T) {
		home := freshHome(t)
		const mine = "# my own zshrc\nalias ll='ls -l'\n"
		if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(mine), 0o644); err != nil {
			t.Fatal(err)
		}
		r := jboot(t, bin, home, "install", "zsh", "--yes")
		r.wantExit(t, run.ExitOK)
		r.wantOutcomes(t, map[string]string{"zsh": "done"})
		b := backups(t, home)
		if len(b) != 1 {
			t.Fatalf("Backups = %v, want exactly one", b)
		}
		if got := readFile(t, b[0]); got != mine {
			t.Errorf("Backup %s holds %q, want the original %q", b[0], got, mine)
		}
		if zshrc := readFile(t, filepath.Join(home, ".zshrc")); zshrc != steps.ManagedConfig {
			t.Errorf("~/.zshrc is not the Managed config:\n%s", zshrc)
		}
	})

	t.Run("--zsh-no-nerd-font writes starship.toml", func(t *testing.T) {
		home := freshHome(t)
		r := jboot(t, bin, home, "install", "zsh", "--yes", "--zsh-no-nerd-font")
		r.wantExit(t, run.ExitOK)
		r.wantOutcomes(t, map[string]string{"zsh": "done"})
		if toml := readFile(t, filepath.Join(home, ".config", "starship.toml")); strings.TrimSpace(toml) == "" {
			t.Error("~/.config/starship.toml is empty")
		}
	})
}

// setup refuses to run anywhere but a throwaway container, as root, and
// returns the jboot binary's absolute path.
func setup(t *testing.T) string {
	t.Helper()
	if os.Getenv("JBOOT_E2E") != "1" {
		t.Skip("set JBOOT_E2E=1 to run the end-to-end tests (they change the machine)")
	}
	if os.Geteuid() != 0 || !(exists("/.dockerenv") || exists("/run/.containerenv")) {
		t.Fatal("the end-to-end tests install packages and change /root: run them as root in a throwaway container")
	}
	bin, err := filepath.Abs(os.Getenv("JBOOT_BIN"))
	if err != nil || os.Getenv("JBOOT_BIN") == "" {
		t.Fatalf("set JBOOT_BIN to the jboot binary (%v)", err)
	}
	wantExecutable(t, bin)
	return bin
}

// dryRunChangesNothing runs the CI Selection with --dry-run and checks that
// $HOME and /etc are unchanged, file by file.
func dryRunChangesNothing(t *testing.T, bin, home string) {
	before := snapshots(t, home, "/etc")
	r := jboot(t, bin, home, slices.Concat(everything, []string{"--dry-run"})...)
	if !r.sum.DryRun {
		t.Error("the Summary JSON doesn't say dry_run")
	}
	if r.code != run.ExitOK && r.code != run.ExitFailed {
		t.Errorf("exit = %d, want 0 or 1", r.code)
	}
	after := snapshots(t, home, "/etc")
	for dir := range before {
		if d := diffSnapshots(before[dir], after[dir]); d != nil {
			t.Errorf("the dry run changed %s:\n%s", dir, strings.Join(d, "\n"))
		}
	}
}

func snapshots(t *testing.T, dirs ...string) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	for _, d := range dirs {
		s, err := snapshot(d)
		if err != nil {
			t.Fatalf("snapshot of %s: %v", d, err)
		}
		out[d] = s
	}
	return out
}

// result is one jboot run.
type result struct {
	code int
	sum  run.SummaryJSON
	out  string
}

// jboot runs bin with args and HOME=home, and reads its Summary JSON. The
// output goes to the test log; when the test fails, so does jboot's log.
func jboot(t *testing.T, bin, home string, args ...string) result {
	t.Helper()
	sumPath := filepath.Join(t.TempDir(), "summary.json")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, slices.Concat(args, []string{"--summary-json", sumPath})...)
	// GITHUB_TOKEN comes through from the environment, for the release lookups.
	cmd.Env = withEnv(os.Environ(), []string{"HOME=" + home, "NO_COLOR=1"}, "ZSH_CUSTOM")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	t.Logf("$ jboot %s\n%s", strings.Join(args, " "), out.String())
	t.Cleanup(func() { logOnFailure(t, home) })

	r := result{out: out.String()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		r.code = exit.ExitCode()
	case err != nil:
		t.Fatalf("jboot didn't run: %v", err)
	}
	b, err := os.ReadFile(sumPath)
	if err != nil {
		t.Fatalf("no Summary JSON (exit %d): %v", r.code, err)
	}
	if err := json.Unmarshal(b, &r.sum); err != nil {
		t.Fatalf("Summary JSON: %v\n%s", err, b)
	}
	if r.sum.ExitCode != r.code {
		t.Errorf("Summary JSON says exit %d, jboot exited %d", r.sum.ExitCode, r.code)
	}
	return r
}

func (r result) wantExit(t *testing.T, code int) {
	t.Helper()
	if r.code != code {
		t.Errorf("exit = %d, want %d", r.code, code)
	}
}

// wantOutcomes checks the outcome of each Step in want, and that a Failed or
// Skipped Step not in want didn't happen.
func (r result) wantOutcomes(t *testing.T, want map[string]string) {
	t.Helper()
	got := map[string]run.StepJSON{}
	for _, s := range r.sum.Steps {
		got[s.ID] = s
	}
	for id, w := range want {
		s, ok := got[id]
		switch {
		case !ok:
			t.Errorf("%s is not in the Summary", id)
		case s.Outcome != w:
			t.Errorf("%s: %s (%s), want %s", id, s.Outcome, s.Detail, w)
		}
	}
	for id, s := range got {
		if _, checked := want[id]; !checked && (s.Outcome == "failed" || s.Outcome == "skipped") {
			t.Errorf("%s: %s (%s)", id, s.Outcome, s.Detail)
		}
	}
}

// logOnFailure prints the newest jboot log in home when the test failed.
func logOnFailure(t *testing.T, home string) {
	if !t.Failed() {
		return
	}
	logs, _ := filepath.Glob(filepath.Join(home, ".cache", "jboot", "run-*.log"))
	if len(logs) == 0 {
		return
	}
	sort.Strings(logs)
	b, err := os.ReadFile(logs[len(logs)-1])
	if err == nil {
		t.Logf("%s:\n%s", logs[len(logs)-1], b)
	}
}

func freshHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("", "jboot-e2e-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	return home
}

func backups(t *testing.T, home string) []string {
	t.Helper()
	b, err := filepath.Glob(filepath.Join(home, ".zshrc.bak.*"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func output(t *testing.T, home string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = withEnv(os.Environ(), []string{"HOME=" + home})
	out, err := cmd.Output()
	if err != nil {
		t.Errorf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

func wantDir(t *testing.T, path string) {
	t.Helper()
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		t.Errorf("%s is not a directory (%v)", path, err)
	}
}

func wantFile(t *testing.T, path string) {
	t.Helper()
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("%s is not a file (%v)", path, err)
	}
}

func wantExecutable(t *testing.T, path string) {
	t.Helper()
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		t.Errorf("%s is not an executable file (%v)", path, err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

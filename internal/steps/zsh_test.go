package steps

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

// zshHarness is a temp $HOME, a fake Exec and a fake HTTP client. By default
// the machine is fully set up: zsh installed, Oh My Zsh and the plugins
// present, Starship installed, ~/.zshrc is the template, zsh is the Default
// shell. Tests change what they need.
type zshHarness struct {
	t         *testing.T
	home      string
	fake      *systemtest.Exec
	sys       *system.System
	downloads []string
	stages    []string
}

func newZshHarness(t *testing.T) *zshHarness {
	t.Setenv("ZSH_CUSTOM", "")
	h := &zshHarness{t: t, home: t.TempDir(), fake: &systemtest.Exec{}}
	h.sys = system.New(system.Facts{User: "me", Home: h.home}, h.fake, t.TempDir())
	h.sys.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		h.downloads = append(h.downloads, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("#!/bin/sh\n"))}, nil
	})}

	h.fake.On("dpkg-query", systemtest.Result{Stdout: "installed"})
	h.fake.On(h.starship()+" --version", systemtest.Result{Stdout: "starship 1.20.0\n"})
	h.fake.On("getent passwd me", systemtest.Result{Stdout: "me:x:1000:1000::/home/me:/usr/bin/zsh\n"})
	h.fake.On("sh -c command -v zsh", systemtest.Result{Stdout: "/usr/bin/zsh\n"})
	h.fake.On("git", systemtest.Result{Stdout: "abc123\n"})
	h.mkdir(".oh-my-zsh")
	for _, p := range zshPlugins {
		h.mkdir(".oh-my-zsh/custom/plugins/" + p)
	}
	h.write(".zshrc", ManagedConfig)
	return h
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (h *zshHarness) path(rel string) string { return filepath.Join(h.home, rel) }
func (h *zshHarness) starship() string       { return h.path(".local/bin/starship") }

func (h *zshHarness) mkdir(rel string) {
	h.t.Helper()
	if err := os.MkdirAll(h.path(rel), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h *zshHarness) write(rel, content string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(rel)), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.path(rel), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *zshHarness) read(rel string) (string, bool) {
	b, err := os.ReadFile(h.path(rel))
	return string(b), err == nil
}

func (h *zshHarness) backups() []string {
	m, _ := filepath.Glob(h.path(".zshrc.bak.*"))
	return m
}

func (h *zshHarness) run(dryRun bool, opts map[string]string) step.Report {
	h.t.Helper()
	if opts == nil {
		opts = map[string]string{"nerd-font": "true", "chsh": "true"}
	}
	z := Zsh{sys: h.sys, now: func() time.Time { return time.Date(2026, 12, 7, 10, 15, 0, 0, time.Local) }}
	return z.Run(context.Background(), step.Env{DryRun: dryRun, Options: opts, Stage: func(m string) { h.stages = append(h.stages, m) }})
}

// changes returns the commands that would change the machine (everything but
// the read-only checks).
func (h *zshHarness) changes() []string {
	var out []string
	for _, l := range h.fake.Lines() {
		switch {
		case strings.HasPrefix(l, "dpkg-query"), strings.HasPrefix(l, "getent"),
			strings.HasPrefix(l, "sh -c command -v zsh"), strings.HasSuffix(l, "--version"),
			strings.Contains(l, "rev-parse HEAD"):
			continue
		}
		out = append(out, strings.ReplaceAll(l, h.home, "~"))
	}
	return out
}

func wantOutcome(t *testing.T, rep step.Report, want step.Outcome) {
	t.Helper()
	if rep.Outcome != want {
		t.Fatalf("outcome = %v (%q), want %v; warnings %q", rep.Outcome, rep.Detail, want, rep.Warnings)
	}
}

func TestZshAlreadyDone(t *testing.T) {
	h := newZshHarness(t)
	rep := h.run(false, nil)
	wantOutcome(t, rep, step.AlreadyDone)
	if len(rep.Warnings) != 0 || len(rep.FollowUps) != 0 {
		t.Errorf("warnings %q, follow-ups %q; want none", rep.Warnings, rep.FollowUps)
	}
	// Plugins are pulled and Starship's installer re-runs, but nothing moved.
	if n := h.fake.Count("git -C"); n != 3*3 {
		t.Errorf("git -C ran %d times, want rev-parse, pull, rev-parse for 3 plugins", n)
	}
	if !slices.Contains(h.downloads, starshipInstaller) {
		t.Errorf("Starship installer not run on a re-run: %q", h.downloads)
	}
	for _, l := range h.fake.Lines() {
		if strings.Contains(l, "root:") {
			t.Errorf("root command on an Already Done machine: %s", l)
		}
	}
	if len(h.backups()) != 0 {
		t.Errorf("Backup made of an identical ~/.zshrc: %v", h.backups())
	}
}

func TestZshFreshInstall(t *testing.T) {
	h := newZshHarness(t)
	for _, rel := range []string{".oh-my-zsh", ".zshrc"} {
		os.RemoveAll(h.path(rel))
	}
	h.fake.On("dpkg-query -W -f=${db:Status-Status} zsh", systemtest.Result{Err: "exit status 1"})
	h.fake.On(h.starship()+" --version", systemtest.Result{Err: "no such file"})
	h.fake.On("getent passwd me", systemtest.Result{Stdout: "me:x:1000:1000::/home/me:/bin/bash\n"})
	// The Oh My Zsh installer writes its own ~/.zshrc when there is none.
	h.fake.OnFunc("sh", func(c system.Cmd) systemtest.Result {
		if slices.Contains(c.Args, "--unattended") {
			h.mkdir(".oh-my-zsh/custom/plugins")
			h.write(".zshrc", "# oh-my-zsh template\n")
		}
		return systemtest.Result{}
	})

	rep := h.run(false, nil)
	wantOutcome(t, rep, step.Done)

	var clones, other []string
	for _, l := range h.changes() {
		if strings.HasPrefix(l, "git clone") {
			clones = append(clones, l)
		} else if !strings.HasPrefix(l, "sh ") {
			other = append(other, l)
		}
	}
	if want := []string{
		"git clone --depth 1 https://github.com/zsh-users/zsh-autosuggestions ~/.oh-my-zsh/custom/plugins/zsh-autosuggestions",
		"git clone --depth 1 https://github.com/zsh-users/zsh-syntax-highlighting ~/.oh-my-zsh/custom/plugins/zsh-syntax-highlighting",
		"git clone --depth 1 https://github.com/zsh-users/zsh-completions ~/.oh-my-zsh/custom/plugins/zsh-completions",
	}; !reflect.DeepEqual(clones, want) {
		t.Errorf("clones = %q, want %q", clones, want)
	}
	if want := []string{
		"root: apt-get update",
		"root: apt-get install -y --no-install-recommends zsh",
		"root: chsh -s /usr/bin/zsh me",
	}; !reflect.DeepEqual(other, want) {
		t.Errorf("other changes = %q, want %q", other, want)
	}
	if want := []string{ohMyZshInstaller, starshipInstaller}; !reflect.DeepEqual(h.downloads, want) {
		t.Errorf("downloads = %q, want %q", h.downloads, want)
	}
	for _, c := range h.fake.Cmds() {
		if c.Name == "sh" && slices.Contains(c.Args, "--unattended") {
			for _, e := range []string{"RUNZSH=no", "CHSH=no", "KEEP_ZSHRC=yes", "ZSH=" + h.path(".oh-my-zsh")} {
				if !slices.Contains(c.Env, e) {
					t.Errorf("Oh My Zsh installer env %q is missing %s", c.Env, e)
				}
			}
		}
		if c.Name == "sh" && slices.Contains(c.Args, "-y") {
			if want := []string{"-y", "-b", h.path(".local/bin")}; !reflect.DeepEqual(c.Args[1:], want) {
				t.Errorf("Starship installer args = %q, want <script> %q", c.Args, want)
			}
		}
	}
	if fi, err := os.Stat(h.path(".local/bin")); err != nil || !fi.IsDir() {
		t.Errorf("~/.local/bin not created: %v", err)
	}
	if got, _ := h.read(".zshrc"); got != ManagedConfig {
		t.Errorf("~/.zshrc is not the Managed config:\n%s", got)
	}
	if len(h.backups()) != 0 {
		t.Errorf("Backup made of the Oh My Zsh installer's ~/.zshrc: %v", h.backups())
	}
	if _, ok := h.read(".config/starship.toml"); ok {
		t.Error("starship.toml written with a Nerd Font")
	}
	want := []string{"Open a new terminal to start using zsh", "Set a Nerd Font (e.g. JetBrainsMono Nerd Font) in your terminal app; on WSL that's Windows Terminal"}
	if !reflect.DeepEqual(rep.FollowUps, want) {
		t.Errorf("follow-ups = %q, want %q", rep.FollowUps, want)
	}
}

func TestZshManagedConfig(t *testing.T) {
	tests := []struct {
		name        string
		zshrc       *string // nil: missing
		wantBackups int
		wantOutcome step.Outcome
	}{
		{"missing is written", nil, 0, step.Done},
		{"identical makes no Backup", &ManagedConfig, 0, step.AlreadyDone},
		{"different makes one Backup", ptr("alias ll='ls -l'\n"), 1, step.Done},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newZshHarness(t)
			os.Remove(h.path(".zshrc"))
			if tt.zshrc != nil {
				h.write(".zshrc", *tt.zshrc)
			}
			h.write(".zshrc.local", "alias hi='echo hi'\n")
			old := time.Now().Add(-time.Hour)
			os.Chtimes(h.path(".zshrc.local"), old, old)

			rep := h.run(false, nil)
			wantOutcome(t, rep, tt.wantOutcome)

			if got, _ := h.read(".zshrc"); got != ManagedConfig {
				t.Errorf("~/.zshrc is not the Managed config:\n%s", got)
			}
			if fi, _ := os.Stat(h.path(".zshrc")); fi.Mode().Perm() != 0o644 {
				t.Errorf("~/.zshrc mode = %v, want 0644", fi.Mode().Perm())
			}
			b := h.backups()
			if len(b) != tt.wantBackups {
				t.Fatalf("backups = %v, want %d", b, tt.wantBackups)
			}
			if tt.wantBackups == 1 {
				if filepath.Base(b[0]) != ".zshrc.bak.20261207-101500" {
					t.Errorf("Backup name = %s", filepath.Base(b[0]))
				}
				if got, _ := os.ReadFile(b[0]); string(got) != *tt.zshrc {
					t.Errorf("Backup content = %q, want the original %q", got, *tt.zshrc)
				}
				if !slices.Contains(h.stages, "Backup of your previous ~/.zshrc: ~/.zshrc.bak.20261207-101500") {
					t.Errorf("no stage line for the Backup: %q", h.stages)
				}
			}
			if got, _ := h.read(".zshrc.local"); got != "alias hi='echo hi'\n" {
				t.Errorf("~/.zshrc.local changed: %q", got)
			}
			if fi, _ := os.Stat(h.path(".zshrc.local")); !fi.ModTime().Equal(old) {
				t.Error("~/.zshrc.local was rewritten")
			}
			if strays, _ := filepath.Glob(h.path(".zshrc.jboot-*")); len(strays) != 0 {
				t.Errorf("temp files left: %v", strays)
			}
		})
	}
}

func TestZshBackupNeverOverwritesABackup(t *testing.T) {
	h := newZshHarness(t)
	h.write(".zshrc", "mine\n")
	h.write(".zshrc.bak.20261207-101500", "older\n")
	wantOutcome(t, h.run(false, nil), step.Done)
	if got, _ := h.read(".zshrc.bak.20261207-101500"); got != "older\n" {
		t.Errorf("existing Backup overwritten: %q", got)
	}
	if got, _ := h.read(".zshrc.bak.20261207-101500-1"); got != "mine\n" {
		t.Errorf("new Backup = %q, want %q", got, "mine\n")
	}
}

func TestZshPromptConfig(t *testing.T) {
	tests := []struct {
		name       string
		existing   bool
		nerdFont   string
		wantPreset bool
	}{
		{"existing kept with a Nerd Font", true, "true", false},
		{"existing kept without a Nerd Font", true, "false", false},
		{"missing with a Nerd Font writes nothing", false, "true", false},
		{"missing without a Nerd Font writes the preset", false, "false", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newZshHarness(t)
			if tt.existing {
				h.write(".config/starship.toml", "# mine\n")
			}
			h.fake.OnFunc(h.starship()+" preset", func(c system.Cmd) systemtest.Result {
				h.write(".config/starship.toml", "# preset\n")
				return systemtest.Result{}
			})
			rep := h.run(false, map[string]string{"nerd-font": tt.nerdFont, "chsh": "true"})

			presets := h.fake.Count(h.starship() + " preset")
			got, ok := h.read(".config/starship.toml")
			switch {
			case tt.existing:
				wantOutcome(t, rep, step.AlreadyDone)
				if presets != 0 || got != "# mine\n" {
					t.Errorf("existing starship.toml touched: %d preset runs, content %q", presets, got)
				}
			case tt.wantPreset:
				wantOutcome(t, rep, step.Done)
				line := h.starship() + " preset plain-text-symbols -o " + h.path(".config/starship.toml")
				if h.fake.Count(line) != 1 || got != "# preset\n" {
					t.Errorf("preset not written: %q", h.fake.Lines())
				}
			default:
				wantOutcome(t, rep, step.AlreadyDone)
				if presets != 0 || ok {
					t.Errorf("starship.toml written with a Nerd Font")
				}
			}
		})
	}
}

func TestZshDefaultShell(t *testing.T) {
	bash := systemtest.Result{Stdout: "me:x:1000:1000::/home/me:/bin/bash\n"}
	tests := []struct {
		name        string
		chsh        string
		container   bool
		getent      systemtest.Result
		chshResult  systemtest.Result
		wantChsh    bool
		wantOutcome step.Outcome
		wantWarning string
	}{
		{"option off", "false", false, bash, systemtest.Result{}, false, step.AlreadyDone, ""},
		{"inside a container", "true", true, bash, systemtest.Result{}, false, step.AlreadyDone, ""},
		{"already zsh", "true", false, systemtest.Result{Stdout: "me:x:1000:1000::/home/me:/bin/zsh\n"}, systemtest.Result{}, false, step.AlreadyDone, ""},
		{"changed", "true", false, bash, systemtest.Result{}, true, step.Done, ""},
		{"chsh failure is a Warning", "true", false, bash, systemtest.Result{Err: "exit status 1", Stderr: "chsh: PAM: Authentication failure"}, true, step.AlreadyDone,
			"couldn't change the Default shell; run: chsh -s /usr/bin/zsh"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newZshHarness(t)
			h.sys.Facts.Container = tt.container
			h.fake.On("getent passwd me", tt.getent)
			h.fake.On("root: chsh", tt.chshResult)

			rep := h.run(false, map[string]string{"nerd-font": "true", "chsh": tt.chsh})
			wantOutcome(t, rep, tt.wantOutcome)
			got := h.fake.Count("root: chsh -s /usr/bin/zsh me")
			if got != map[bool]int{true: 1}[tt.wantChsh] || h.fake.Count("chsh") != got {
				t.Errorf("chsh ran %d times, want %t: %q", got, tt.wantChsh, h.fake.Lines())
			}
			var wantW []string
			if tt.wantWarning != "" {
				wantW = []string{tt.wantWarning}
			}
			if !reflect.DeepEqual(rep.Warnings, wantW) {
				t.Errorf("warnings = %q, want %q", rep.Warnings, wantW)
			}
		})
	}
}

func TestZshPluginsAndStarshipUpdates(t *testing.T) {
	tests := []struct {
		name        string
		script      func(h *zshHarness)
		wantOutcome step.Outcome
		wantWarning string
	}{
		{
			name: "pull moves HEAD",
			script: func(h *zshHarness) {
				pulled := false
				h.fake.OnFunc("git -C "+h.path(".oh-my-zsh/custom/plugins/zsh-completions")+" pull", func(system.Cmd) systemtest.Result {
					pulled = true
					return systemtest.Result{}
				})
				h.fake.OnFunc("git -C "+h.path(".oh-my-zsh/custom/plugins/zsh-completions")+" rev-parse", func(system.Cmd) systemtest.Result {
					if pulled {
						return systemtest.Result{Stdout: "def456\n"}
					}
					return systemtest.Result{Stdout: "abc123\n"}
				})
			},
			wantOutcome: step.Done,
		},
		{
			name: "pull failure is a Warning",
			script: func(h *zshHarness) {
				h.fake.On("git -C "+h.path(".oh-my-zsh/custom/plugins/zsh-autosuggestions")+" pull", systemtest.Result{Err: "exit status 128", Stderr: "fatal: Not possible to fast-forward"})
			},
			wantOutcome: step.AlreadyDone,
			wantWarning: "couldn't update the zsh-autosuggestions plugin (git pull --ff-only failed); see the log",
		},
		{
			name: "new Starship version",
			script: func(h *zshHarness) {
				updated := false
				h.fake.OnFunc("sh", func(c system.Cmd) systemtest.Result {
					updated = updated || slices.Contains(c.Args, "-y")
					return systemtest.Result{}
				})
				h.fake.OnFunc(h.starship()+" --version", func(system.Cmd) systemtest.Result {
					if updated {
						return systemtest.Result{Stdout: "starship 1.21.0\n"}
					}
					return systemtest.Result{Stdout: "starship 1.20.0\n"}
				})
			},
			wantOutcome: step.Done,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newZshHarness(t)
			tt.script(h)
			rep := h.run(false, nil)
			wantOutcome(t, rep, tt.wantOutcome)
			var wantW []string
			if tt.wantWarning != "" {
				wantW = []string{tt.wantWarning}
			}
			if !reflect.DeepEqual(rep.Warnings, wantW) {
				t.Errorf("warnings = %q, want %q", rep.Warnings, wantW)
			}
		})
	}
}

func TestZshFailures(t *testing.T) {
	tests := []struct {
		name       string
		script     func(h *zshHarness)
		wantDetail string
	}{
		{
			name: "Oh My Zsh installer fails",
			script: func(h *zshHarness) {
				os.RemoveAll(h.path(".oh-my-zsh"))
				h.fake.On("sh", systemtest.Result{Err: "exit status 1", Stderr: "git: not found"})
			},
			wantDetail: "git: not found",
		},
		{
			name: "plugin clone fails",
			script: func(h *zshHarness) {
				os.RemoveAll(h.path(".oh-my-zsh/custom/plugins/zsh-completions"))
				h.fake.On("git clone", systemtest.Result{Err: "exit status 128", Stderr: "fatal: unable to access"})
			},
			wantDetail: "unable to access",
		},
		{
			name: "Starship installer fails",
			script: func(h *zshHarness) {
				h.fake.On("sh", systemtest.Result{Err: "exit status 1", Stderr: "tar: not found"})
			},
			wantDetail: "tar: not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newZshHarness(t)
			h.write(".zshrc", "mine\n")
			tt.script(h)
			rep := h.run(false, nil)
			wantOutcome(t, rep, step.Failed)
			if !strings.Contains(rep.Detail, tt.wantDetail) {
				t.Errorf("detail = %q, want %q", rep.Detail, tt.wantDetail)
			}
			if got, _ := h.read(".zshrc"); got != "mine\n" || len(h.backups()) != 0 {
				t.Errorf("~/.zshrc touched after a failure: %q, backups %v", got, h.backups())
			}
			if len(rep.FollowUps) != 0 {
				t.Errorf("follow-ups on a Failure: %q", rep.FollowUps)
			}
		})
	}
}

func TestZshDryRun(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(h *zshHarness)
		wantOutcome step.Outcome
	}{
		{"fully set up", func(h *zshHarness) { h.write(".config/starship.toml", "# mine\n") }, step.AlreadyDone},
		{"empty $HOME", func(h *zshHarness) {
			os.RemoveAll(h.home)
			os.Mkdir(h.home, 0o755)
			h.fake.On("dpkg-query", systemtest.Result{Err: "exit status 1"})
			h.fake.On(h.starship()+" --version", systemtest.Result{Err: "no such file"})
			h.fake.On("getent passwd me", systemtest.Result{Stdout: "me:x:1000:1000::/home/me:/bin/bash\n"})
		}, step.Done},
		{"different ~/.zshrc, no Nerd Font", func(h *zshHarness) {
			h.write(".zshrc", "mine\n")
		}, step.Done},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newZshHarness(t)
			tt.setup(h)
			before := snapshot(t, h.home)

			rep := h.run(true, map[string]string{"nerd-font": "false", "chsh": "true"})
			wantOutcome(t, rep, tt.wantOutcome)

			if after := snapshot(t, h.home); !reflect.DeepEqual(before, after) {
				t.Errorf("a dry run changed $HOME:\nbefore %v\nafter  %v", before, after)
			}
			if c := h.changes(); len(c) != 0 {
				t.Errorf("a dry run ran commands that change things: %q", c)
			}
			if len(h.downloads) != 0 {
				t.Errorf("a dry run downloaded %q", h.downloads)
			}
			if len(rep.FollowUps) != 0 {
				t.Errorf("follow-ups on a dry run: %q", rep.FollowUps)
			}
		})
	}
}

// snapshot maps every path under root to its content ("<dir>" for dirs).
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			m[p] = "<dir>"
			return nil
		}
		b, err := os.ReadFile(p)
		m[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ptr[T any](v T) *T { return &v }

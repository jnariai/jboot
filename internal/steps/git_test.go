package steps

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

const (
	testGitKey   = "-----BEGIN PGP PUBLIC KEY BLOCK-----\ngit-core\n"
	distroGitVer = "1:2.43.0-1ubuntu7.3"
	ppaGitVer    = "1:2.52.0-0ppa1~ubuntu24.04.1"
)

// gitHarness is a temp root for /etc, a fake Exec and a fake HTTP client,
// like dockerHarness. apt knows the PPA's git once the sources file exists
// and `apt-get update` ran after it. By default the PPA is set up and its git
// installed.
type gitHarness struct {
	t         *testing.T
	root      string
	fake      *systemtest.Exec
	sys       *system.System
	stages    []string
	downloads []string

	installed string // git version installed; "" means none
	ppaLists  bool   // apt's lists include the PPA
}

func newGitHarness(t *testing.T) *gitHarness {
	h := &gitHarness{t: t, root: t.TempDir(), fake: &systemtest.Exec{}, installed: ppaGitVer, ppaLists: true}
	h.sys = system.New(system.Facts{OSID: "ubuntu", Codename: "noble", Arch: "amd64", Systemd: true, User: "me"}, h.fake, t.TempDir())
	h.sys.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		h.downloads = append(h.downloads, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(testGitKey))}, nil
	})}
	h.fake.OnFunc("dpkg-query", func(system.Cmd) systemtest.Result {
		if h.installed != "" {
			return systemtest.Result{Stdout: "installed"}
		}
		return systemtest.Result{Err: "exit status 1"}
	})
	h.fake.OnFunc("root: apt-get update", func(system.Cmd) systemtest.Result {
		_, err := os.Stat(h.path(gitCoreSources))
		h.ppaLists = err == nil
		return systemtest.Result{}
	})
	h.fake.OnFunc("apt-cache policy git", func(c system.Cmd) systemtest.Result {
		if !slices.Contains(c.Env, "LC_ALL=C") {
			return systemtest.Result{Stdout: "git:\n  Installiert: ?\n"}
		}
		inst := h.installed
		if inst == "" {
			inst = "(none)"
		}
		return systemtest.Result{Stdout: "git:\n  Installed: " + inst + "\n  Candidate: " + h.candidate() + "\n  Version table:\n"}
	})
	h.fake.OnFunc("root: apt-get install", func(system.Cmd) systemtest.Result { h.installed = h.candidate(); return systemtest.Result{} })
	h.fake.OnFunc("root: install -D", func(c system.Cmd) systemtest.Result {
		b, err := os.ReadFile(c.Args[3])
		if err == nil {
			err = os.MkdirAll(filepath.Dir(c.Args[4]), 0o755)
		}
		if err == nil {
			err = os.WriteFile(c.Args[4], b, 0o644)
		}
		if err != nil {
			return systemtest.Result{Err: err.Error()}
		}
		return systemtest.Result{}
	})
	h.write(gitCoreKey, testGitKey)
	h.write(gitCoreSources, gitCoreSourcesFile("noble"))
	return h
}

func (h *gitHarness) candidate() string {
	if h.ppaLists {
		return ppaGitVer
	}
	return distroGitVer
}

func (h *gitHarness) path(abs string) string { return filepath.Join(h.root, abs) }

func (h *gitHarness) write(abs, content string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(abs)), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.path(abs), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// fresh is a machine where Base installed the distribution's git.
func (h *gitHarness) fresh() {
	h.t.Helper()
	for _, p := range []string{gitCoreKey, gitCoreSources} {
		if err := os.Remove(h.path(p)); err != nil {
			h.t.Fatal(err)
		}
	}
	h.installed, h.ppaLists = distroGitVer, false
}

func (h *gitHarness) run(dryRun bool) step.Report {
	h.t.Helper()
	h.stages = nil
	return Git{sys: h.sys, root: h.root}.Run(context.Background(), step.Env{DryRun: dryRun, Stage: func(m string) { h.stages = append(h.stages, m) }})
}

// changes returns the root commands, with install's target relative to root.
func (h *gitHarness) changes() []string {
	var out []string
	for _, c := range h.fake.Cmds() {
		if !c.Root {
			continue
		}
		l := systemtest.Line(c)
		if c.Name == "install" {
			l = "root: install " + strings.TrimPrefix(c.Args[4], h.root)
		}
		out = append(out, l)
	}
	return out
}

func TestGitCoreSourcesFile(t *testing.T) {
	want := "Types: deb\nURIs: https://ppa.launchpadcontent.net/git-core/ppa/ubuntu\nSuites: noble\nComponents: main\nSigned-By: /etc/apt/keyrings/git-core.asc\n"
	if got := gitCoreSourcesFile("noble"); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestAptPolicy(t *testing.T) {
	out := "git:\n  Installed: 1:2.43.0-1ubuntu7.3\n  Candidate: 1:2.52.0-0ppa1\n  Version table:\n     1:2.52.0-0ppa1 500\n        500 https://ppa.launchpadcontent.net/git-core/ppa/ubuntu noble/main amd64 Packages\n"
	if i, c := aptPolicy(out); i != "1:2.43.0-1ubuntu7.3" || c != "1:2.52.0-0ppa1" {
		t.Errorf("installed %q, candidate %q", i, c)
	}
	if i, c := aptPolicy(""); i != "" || c != "" {
		t.Errorf("empty output gave %q, %q", i, c)
	}
}

func TestGitAlreadyDone(t *testing.T) {
	h := newGitHarness(t)
	rep := h.run(false)
	wantOutcome(t, rep, step.AlreadyDone)
	if c := h.changes(); len(c) != 0 {
		t.Errorf("changes = %q (an Already Done Run must need no root)", c)
	}
	if len(h.downloads) != 0 {
		t.Errorf("downloads = %q", h.downloads)
	}
}

func TestGitFreshUbuntu(t *testing.T) {
	h := newGitHarness(t)
	h.fresh()
	rep := h.run(false)
	wantOutcome(t, rep, step.Done)
	want := []string{
		"root: install " + gitCoreKey,
		"root: install " + gitCoreSources,
		"root: apt-get update",
		"root: apt-get install -y --no-install-recommends git",
	}
	if got := h.changes(); !slices.Equal(got, want) {
		t.Errorf("changes\n got %q\nwant %q", got, want)
	}
	if !slices.Equal(h.downloads, []string{gitCoreKeyURL}) {
		t.Errorf("downloads = %q", h.downloads)
	}
	if h.installed != ppaGitVer {
		t.Errorf("installed %q", h.installed)
	}
	if !slices.Contains(h.stages, "upgrade git to "+ppaGitVer) {
		t.Errorf("stages = %q", h.stages)
	}

	// A second Run (new System, same machine) finds everything in place.
	h2 := newGitHarness(t)
	h2.root, h2.installed, h2.ppaLists = h.root, h.installed, h.ppaLists
	wantOutcome(t, h2.run(false), step.AlreadyDone)
	if c := h2.changes(); len(c) != 0 {
		t.Errorf("second Run changed: %q", c)
	}
}

func TestGitPartialStates(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*gitHarness)
		want  []string
	}{
		{"a newer git in the PPA",
			func(h *gitHarness) { h.installed = distroGitVer },
			[]string{"root: apt-get update", "root: apt-get install -y --no-install-recommends git"}},
		{"outdated sources are rewritten",
			func(h *gitHarness) { h.write(gitCoreSources, gitCoreSourcesFile("jammy")) },
			[]string{"root: install " + gitCoreSources, "root: apt-get update"}},
		{"git not installed at all",
			func(h *gitHarness) { h.installed = "" },
			[]string{"root: apt-get update", "root: apt-get install -y --no-install-recommends git"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newGitHarness(t)
			tc.setup(h)
			wantOutcome(t, h.run(false), step.Done)
			if got := h.changes(); !slices.Equal(got, tc.want) {
				t.Errorf("changes\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestGitOtherDistributions(t *testing.T) {
	for _, installed := range []bool{true, false} {
		h := newGitHarness(t)
		h.sys.Facts.OSID, h.sys.Facts.Codename = "debian", "bookworm"
		if !installed {
			h.installed = ""
		}
		rep := h.run(false)
		var want []string
		outcome := step.AlreadyDone
		if !installed {
			want = []string{"root: apt-get update", "root: apt-get install -y --no-install-recommends git"}
			outcome = step.Done
		}
		wantOutcome(t, rep, outcome)
		if got := h.changes(); !slices.Equal(got, want) {
			t.Errorf("installed=%v: changes %q, want %q", installed, got, want)
		}
		if h.fake.Count("apt-cache") != 0 || len(h.downloads) != 0 {
			t.Errorf("looked at the PPA on debian: %q %q", h.fake.Lines(), h.downloads)
		}
		if !slices.Equal(rep.Notes, []string{gitDistroNote}) {
			t.Errorf("notes = %q", rep.Notes)
		}
	}
}

func TestGitFailures(t *testing.T) {
	t.Run("no codename", func(t *testing.T) {
		h := newGitHarness(t)
		h.sys.Facts.Codename = ""
		rep := h.run(false)
		wantOutcome(t, rep, step.Failed)
		if len(h.fake.Lines()) != 0 {
			t.Errorf("commands ran: %q", h.fake.Lines())
		}
	})
	t.Run("key download", func(t *testing.T) {
		h := newGitHarness(t)
		h.fresh()
		h.sys.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader(""))}, nil
		})}
		rep := h.run(false)
		wantOutcome(t, rep, step.Failed)
		if !strings.Contains(rep.Detail, "404") {
			t.Errorf("detail = %q", rep.Detail)
		}
	})
	for _, prefix := range []string{"root: apt-get update", "root: apt-get install", "apt-cache policy git"} {
		t.Run(prefix, func(t *testing.T) {
			h := newGitHarness(t)
			h.fresh()
			h.fake.On(prefix, systemtest.Result{Err: "exit status 100", Stderr: "no network"})
			wantOutcome(t, h.run(false), step.Failed)
		})
	}
}

func TestGitDryRun(t *testing.T) {
	h := newGitHarness(t)
	h.fresh()
	before := snapshot(t, h.root)
	rep := h.run(true)
	wantOutcome(t, rep, step.Done)
	if c := h.changes(); len(c) != 0 {
		t.Errorf("a dry run ran root commands: %q", c)
	}
	if after := snapshot(t, h.root); len(after) != len(before) || len(h.downloads) != 0 {
		t.Errorf("a dry run wrote files %v or downloaded %q", after, h.downloads)
	}
	for _, want := range []string{
		"would add the git-core PPA's signing key to " + gitCoreKey,
		"would write " + gitCoreSources,
		"would install the newest git from the PPA",
	} {
		if !slices.Contains(h.stages, want) {
			t.Errorf("missing stage %q in %q", want, h.stages)
		}
	}
}

func TestGitInfoNeedsNoSystem(t *testing.T) {
	info := Git{}.Info()
	if info.ID != "git" || info.Hidden || !slices.Equal(info.Requires, []string{"base"}) {
		t.Errorf("info = %+v", info)
	}
}

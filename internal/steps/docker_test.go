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

const testDockerKey = "-----BEGIN PGP PUBLIC KEY BLOCK-----\ndocker\n"

// dockerHarness is a temp filesystem root for /etc, a fake Exec and a fake
// HTTP client. Its fakes keep state, so a second Run sees what the first one
// changed. By default the machine is fully set up: Ubuntu noble with systemd,
// the key and sources in place, the packages installed, the service enabled
// and running, and the user in the docker group.
type dockerHarness struct {
	t         *testing.T
	root      string
	fake      *systemtest.Exec
	sys       *system.System
	stages    []string
	downloads []string

	installed   bool // the Docker packages
	enabled     bool // the docker service
	groupExists bool
	inGroup     bool
	access      bool // `docker info` works without sudo in this session
	acl         bool // the acl package
	uid         int  // who ~/.docker should belong to
}

func newDockerHarness(t *testing.T) *dockerHarness {
	h := &dockerHarness{t: t, root: t.TempDir(), fake: &systemtest.Exec{},
		installed: true, enabled: true, groupExists: true, inGroup: true, access: true, acl: true, uid: os.Getuid()}
	h.sys = system.New(system.Facts{OSID: "ubuntu", Codename: "noble", Arch: "amd64", Systemd: true, User: "me", Home: t.TempDir()}, h.fake, t.TempDir())
	h.sys.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		h.downloads = append(h.downloads, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(testDockerKey))}, nil
	})}

	h.fake.OnFunc("dpkg-query", func(c system.Cmd) systemtest.Result {
		if (c.Args[len(c.Args)-1] == "acl" && h.acl) || (c.Args[len(c.Args)-1] != "acl" && h.installed) {
			return systemtest.Result{Stdout: "installed"}
		}
		return systemtest.Result{Err: "exit status 1"}
	})
	h.fake.OnFunc("root: apt-get install", func(c system.Cmd) systemtest.Result {
		if slices.Contains(c.Args, "acl") {
			h.acl = true
		} else {
			// docker-ce's postinst creates the group.
			h.installed, h.groupExists = true, true
		}
		return systemtest.Result{}
	})
	h.fake.OnFunc("getent group docker", func(system.Cmd) systemtest.Result {
		if h.groupExists {
			return systemtest.Result{Stdout: "docker:x:999:me\n"}
		}
		return systemtest.Result{Err: "exit status 2"}
	})
	h.fake.OnFunc("root: groupadd docker", func(system.Cmd) systemtest.Result { h.groupExists = true; return systemtest.Result{} })
	h.fake.OnFunc("docker info", func(system.Cmd) systemtest.Result {
		if h.access {
			return systemtest.Result{}
		}
		return systemtest.Result{Err: "exit status 1", Stderr: "permission denied while trying to connect to the Docker daemon socket"}
	})
	h.fake.On("root: docker info", systemtest.Result{})
	h.fake.OnFunc("root: setfacl -m u:me:rw "+dockerSocket, func(system.Cmd) systemtest.Result { h.access = true; return systemtest.Result{} })
	h.fake.OnFunc("root: chown -R me:", func(system.Cmd) systemtest.Result { h.uid = os.Getuid(); return systemtest.Result{} })
	h.fake.OnFunc("systemctl is-enabled docker", func(system.Cmd) systemtest.Result {
		if h.enabled {
			return systemtest.Result{Stdout: "enabled\n"}
		}
		return systemtest.Result{Stdout: "disabled\n", Err: "exit status 1"}
	})
	h.fake.OnFunc("systemctl is-active docker", func(system.Cmd) systemtest.Result {
		if h.enabled {
			return systemtest.Result{Stdout: "active\n"}
		}
		return systemtest.Result{Stdout: "inactive\n", Err: "exit status 3"}
	})
	h.fake.OnFunc("root: systemctl enable --now docker", func(system.Cmd) systemtest.Result { h.enabled = true; return systemtest.Result{} })
	h.fake.OnFunc("id -nG me", func(system.Cmd) systemtest.Result {
		if h.inGroup {
			return systemtest.Result{Stdout: "me adm sudo docker\n"}
		}
		return systemtest.Result{Stdout: "me adm sudo\n"}
	})
	h.fake.OnFunc("root: usermod -aG docker me", func(system.Cmd) systemtest.Result { h.inGroup = true; return systemtest.Result{} })
	// `install -D -m <mode> <src> <dst>` really copies, so later reads see it.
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

	h.write(dockerKey, testDockerKey)
	h.write(dockerSources, dockerSourcesFile("ubuntu", "noble", "amd64"))
	return h
}

func (h *dockerHarness) path(abs string) string { return filepath.Join(h.root, abs) }

func (h *dockerHarness) write(abs, content string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(abs)), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.path(abs), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// dockerConfig creates ~/.docker/config.json.
func (h *dockerHarness) dockerConfig() {
	h.t.Helper()
	dir := filepath.Join(h.sys.Facts.Home, ".docker")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *dockerHarness) read(abs string) (string, bool) {
	b, err := os.ReadFile(h.path(abs))
	return string(b), err == nil
}

// fresh makes the machine one where Docker was never installed.
func (h *dockerHarness) fresh() {
	h.t.Helper()
	for _, p := range []string{dockerKey, dockerSources} {
		if err := os.Remove(h.path(p)); err != nil {
			h.t.Fatal(err)
		}
	}
	h.installed, h.enabled, h.groupExists, h.inGroup, h.access = false, false, false, false, false
}

func (h *dockerHarness) run(dryRun bool) step.Report {
	h.t.Helper()
	h.stages = nil
	d := Docker{sys: h.sys, root: h.root, uid: func() int { return h.uid }}
	return d.Run(context.Background(), step.Env{DryRun: dryRun, Stage: func(m string) { h.stages = append(h.stages, m) }})
}

// changes returns the commands that change the machine: the root ones,
// except the final `docker info` check. $HOME is written as HOME.
func (h *dockerHarness) changes() []string {
	var out []string
	for _, c := range h.fake.Cmds() {
		l := systemtest.Line(c)
		if !c.Root || l == "root: docker info" {
			continue
		}
		if c.Name == "install" {
			l = "root: install " + strings.TrimPrefix(c.Args[4], h.root)
		}
		out = append(out, strings.ReplaceAll(l, h.sys.Facts.Home, "HOME"))
	}
	return out
}

func TestMergeWSLConf(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"no file", "", "[boot]\nsystemd=true\n"},
		{"no [boot] section",
			"[automount]\nenabled = true\n",
			"[automount]\nenabled = true\n\n[boot]\nsystemd=true\n"},
		{"no [boot] and no trailing newline",
			"[network]\nhostname=box",
			"[network]\nhostname=box\n\n[boot]\nsystemd=true\n"},
		{"[boot] with systemd=false",
			"[boot]\nsystemd=false\n",
			"[boot]\nsystemd=true\n"},
		{"[boot] with other keys",
			"[boot]\ncommand = service ssh start\n",
			"[boot]\nsystemd=true\ncommand = service ssh start\n"},
		{"other sections are preserved",
			"# my config\n[automount]\noptions = \"metadata\"\n\n[boot]\nsystemd = false\ncommand=echo hi\n\n[user]\ndefault=me\n",
			"# my config\n[automount]\noptions = \"metadata\"\n\n[boot]\nsystemd=true\ncommand=echo hi\n\n[user]\ndefault=me\n"},
		{"already true is untouched",
			"[boot]\nsystemd = TRUE # on\n[user]\ndefault=me\n",
			"[boot]\nsystemd = TRUE # on\n[user]\ndefault=me\n"},
		{"systemd in another section is not the boot key",
			"[user]\nsystemd=false\n",
			"[user]\nsystemd=false\n\n[boot]\nsystemd=true\n"},
		{"a commented-out key is ignored",
			"[boot]\n# systemd=false\n",
			"[boot]\nsystemd=true\n# systemd=false\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeWSLConf(tc.in)
			if got != tc.want {
				t.Errorf("mergeWSLConf(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
			if again := mergeWSLConf(got); again != got {
				t.Errorf("not idempotent: %q → %q", got, again)
			}
		})
	}
}

func TestDockerSourcesFile(t *testing.T) {
	tests := []struct{ osID, codename, arch, want string }{
		{"ubuntu", "noble", "amd64", "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n"},
		{"ubuntu", "jammy", "arm64", "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: jammy\nComponents: stable\nArchitectures: arm64\nSigned-By: /etc/apt/keyrings/docker.asc\n"},
		{"debian", "bookworm", "amd64", "Types: deb\nURIs: https://download.docker.com/linux/debian\nSuites: bookworm\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n"},
		{"debian", "bookworm", "arm64", "Types: deb\nURIs: https://download.docker.com/linux/debian\nSuites: bookworm\nComponents: stable\nArchitectures: arm64\nSigned-By: /etc/apt/keyrings/docker.asc\n"},
	}
	for _, tc := range tests {
		if got := dockerSourcesFile(tc.osID, tc.codename, tc.arch); got != tc.want {
			t.Errorf("%s/%s/%s:\n got %q\nwant %q", tc.osID, tc.codename, tc.arch, got, tc.want)
		}
	}
}

func TestDockerRefusesBeforeAnyCommand(t *testing.T) {
	tests := []struct {
		name   string
		facts  func(*system.Facts)
		detail string
	}{
		{"fedora", func(f *system.Facts) { f.OSID = "fedora" }, "only Debian and Ubuntu are supported"},
		{"linuxmint", func(f *system.Facts) { f.OSID = "linuxmint" }, "only Debian and Ubuntu are supported"},
		{"no os-release ID", func(f *system.Facts) { f.OSID = "" }, "only Debian and Ubuntu are supported"},
		{"no codename", func(f *system.Facts) { f.Codename = "" }, "VERSION_CODENAME"},
		{"no systemd outside WSL", func(f *system.Facts) { f.Systemd = false }, "Docker needs it"},
		{"no systemd in a container", func(f *system.Facts) { f.Systemd, f.Container, f.Root = false, true, true }, "Docker needs it"},
	}
	for _, tc := range tests {
		for _, dry := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				h := newDockerHarness(t)
				tc.facts(&h.sys.Facts)
				rep := h.run(dry)
				wantOutcome(t, rep, step.Failed)
				if !strings.Contains(rep.Detail, tc.detail) {
					t.Errorf("detail = %q, want it to contain %q", rep.Detail, tc.detail)
				}
				if l := h.fake.Lines(); len(l) != 0 {
					t.Errorf("commands ran: %q", l)
				}
				if len(rep.FollowUps) != 0 {
					t.Errorf("follow-ups = %q", rep.FollowUps)
				}
			})
		}
	}
}

func TestDockerAlreadyDone(t *testing.T) {
	for _, osID := range []string{"ubuntu", "debian"} {
		t.Run(osID, func(t *testing.T) {
			h := newDockerHarness(t)
			h.sys.Facts.OSID, h.sys.Facts.Codename = osID, "bookworm"
			h.write(dockerSources, dockerSourcesFile(osID, "bookworm", "amd64"))
			rep := h.run(false)
			wantOutcome(t, rep, step.AlreadyDone)
			if c := h.changes(); len(c) != 0 {
				t.Errorf("changes = %q", c)
			}
			if h.fake.Count("root: docker info") != 1 {
				t.Errorf("docker info not checked: %q", h.fake.Lines())
			}
			if len(rep.FollowUps)+len(rep.Warnings) != 0 || len(h.downloads) != 0 {
				t.Errorf("follow-ups %q, warnings %q, downloads %q", rep.FollowUps, rep.Warnings, h.downloads)
			}
		})
	}
}

func TestDockerFreshInstall(t *testing.T) {
	h := newDockerHarness(t)
	h.fresh()
	rep := h.run(false)
	wantOutcome(t, rep, step.Done)
	want := []string{
		"root: install " + dockerKey,
		"root: install " + dockerSources,
		"root: apt-get update",
		"root: apt-get install -y --no-install-recommends " + strings.Join(dockerPackages, " "),
		"root: systemctl enable --now docker",
		"root: usermod -aG docker me",
		"root: setfacl -m u:me:rw " + dockerSocket,
	}
	if got := h.changes(); !slices.Equal(got, want) {
		t.Errorf("changes\n got %q\nwant %q", got, want)
	}
	if !slices.Equal(h.downloads, []string{"https://download.docker.com/linux/ubuntu/gpg"}) {
		t.Errorf("downloads = %q", h.downloads)
	}
	if got, _ := h.read(dockerKey); got != testDockerKey {
		t.Errorf("key = %q", got)
	}
	if got, _ := h.read(dockerSources); got != dockerSourcesFile("ubuntu", "noble", "amd64") {
		t.Errorf("sources = %q", got)
	}
	if len(rep.FollowUps) != 0 || len(rep.Warnings) != 0 {
		t.Errorf("follow-ups %q, warnings %q", rep.FollowUps, rep.Warnings)
	}
	if !slices.Equal(rep.Notes, []string{dockerAccessNote}) {
		t.Errorf("notes = %q", rep.Notes)
	}
	if h.fake.Count("root: docker info") != 1 {
		t.Error("docker info not checked")
	}

	// A second Run finds everything in place.
	h2 := newDockerHarnessFrom(h)
	rep = h2.run(false)
	wantOutcome(t, rep, step.AlreadyDone)
	if c := h2.changes(); len(c) != 0 {
		t.Errorf("second Run changed: %q", c)
	}
}

// newDockerHarnessFrom is a fresh harness (new fake Exec, new System) that
// keeps h's machine state: its filesystem root and fake package, service and
// group state.
func newDockerHarnessFrom(h *dockerHarness) *dockerHarness {
	n := newDockerHarness(h.t)
	n.root, n.sys.Facts.Home = h.root, h.sys.Facts.Home
	n.installed, n.enabled, n.groupExists, n.inGroup, n.access, n.acl, n.uid = h.installed, h.enabled, h.groupExists, h.inGroup, h.access, h.acl, h.uid
	return n
}

func TestDockerPartialStates(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*dockerHarness)
		want      []string
		followUps []string
	}{
		{"not in the group yet",
			func(h *dockerHarness) { h.inGroup, h.access = false, false },
			[]string{"root: usermod -aG docker me", "root: setfacl -m u:me:rw " + dockerSocket}, nil},
		{"the docker group doesn't exist",
			func(h *dockerHarness) { h.groupExists, h.inGroup, h.access = false, false, false },
			[]string{"root: groupadd docker", "root: usermod -aG docker me", "root: setfacl -m u:me:rw " + dockerSocket}, nil},
		{"in the group but not in this session",
			func(h *dockerHarness) { h.access = false },
			[]string{"root: setfacl -m u:me:rw " + dockerSocket}, nil},
		{"no acl package installs it first",
			func(h *dockerHarness) { h.access, h.acl = false, false },
			[]string{"root: apt-get update", "root: apt-get install -y --no-install-recommends acl", "root: setfacl -m u:me:rw " + dockerSocket}, nil},
		{"~/.docker owned by someone else",
			func(h *dockerHarness) {
				h.dockerConfig()
				h.uid = os.Getuid() + 1
			},
			[]string{"root: chown -R me: " + filepath.Join("HOME", ".docker")}, nil},
		{"~/.docker already mine",
			func(h *dockerHarness) { h.dockerConfig() },
			nil, nil},
		{"the service is stopped",
			func(h *dockerHarness) { h.enabled = false },
			[]string{"root: systemctl enable --now docker"}, nil},
		{"outdated sources are rewritten, packages present so no update",
			func(h *dockerHarness) { h.write(dockerSources, dockerSourcesFile("ubuntu", "jammy", "amd64")) },
			[]string{"root: install " + dockerSources}, nil},
		{"outdated sources and missing packages update apt first",
			func(h *dockerHarness) {
				h.write(dockerSources, "deb https://example.com stable main\n")
				h.installed = false
			},
			[]string{"root: install " + dockerSources, "root: apt-get update",
				"root: apt-get install -y --no-install-recommends " + strings.Join(dockerPackages, " ")}, nil},
		{"root in a container needs no group",
			func(h *dockerHarness) {
				h.inGroup, h.access, h.sys.Facts.Root, h.sys.Facts.Container = false, false, true, true
				h.uid = os.Getuid() + 1
				h.dockerConfig()
			},
			nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newDockerHarness(t)
			tc.setup(h)
			rep := h.run(false)
			outcome := step.Done
			if len(tc.want) == 0 {
				outcome = step.AlreadyDone
			}
			wantOutcome(t, rep, outcome)
			if got := h.changes(); !slices.Equal(got, tc.want) {
				t.Errorf("changes\n got %q\nwant %q", got, tc.want)
			}
			if !slices.Equal(rep.FollowUps, tc.followUps) {
				t.Errorf("follow-ups = %q, want %q", rep.FollowUps, tc.followUps)
			}
		})
	}
	t.Run("root never checks the group or the socket", func(t *testing.T) {
		h := newDockerHarness(t)
		h.sys.Facts.Root = true
		h.run(false)
		if n := h.fake.Count("id") + h.fake.Count("getent") + h.fake.Count("docker info") - h.fake.Count("root: docker info"); n != 0 {
			t.Errorf("user checks ran as root: %q", h.fake.Lines())
		}
	})
	t.Run("no socket access is a Warning, not a failure", func(t *testing.T) {
		h := newDockerHarness(t)
		h.access = false
		h.fake.On("root: setfacl -m u:me:rw "+dockerSocket, systemtest.Result{Err: "exit status 1", Stderr: "Operation not supported"})
		rep := h.run(false)
		wantOutcome(t, rep, step.AlreadyDone)
		if !slices.Equal(rep.Warnings, []string{dockerAccessWarn}) || !slices.Equal(rep.FollowUps, []string{dockerGroupFollow}) {
			t.Errorf("warnings %q, follow-ups %q", rep.Warnings, rep.FollowUps)
		}
		if len(rep.Notes) != 0 {
			t.Errorf("notes = %q", rep.Notes)
		}
	})
}

func TestDockerFailures(t *testing.T) {
	tests := []struct {
		// prefix overrides the harness rule, so it must be at least as long.
		name, prefix string
		fresh        bool
		detail       string
	}{
		{"key download", "", true, "download"},
		{"apt-get update", "root: apt-get update", true, "no network"},
		{"apt-get install", "root: apt-get install", true, "no network"},
		{"systemctl", "root: systemctl enable --now docker", true, "no network"},
		{"usermod", "root: usermod -aG docker me", true, "no network"},
		{"docker info", "root: docker info", false, "docker info"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newDockerHarness(t)
			if tc.fresh {
				h.fresh()
			}
			if tc.prefix != "" {
				h.fake.On(tc.prefix, systemtest.Result{Err: "exit status 100", Stderr: "no network"})
			} else {
				h.sys.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader(""))}, nil
				})}
			}
			rep := h.run(false)
			wantOutcome(t, rep, step.Failed)
			if !strings.Contains(rep.Detail, tc.detail) {
				t.Errorf("detail = %q, want %q", rep.Detail, tc.detail)
			}
			if len(rep.FollowUps) != 0 {
				t.Errorf("follow-ups = %q", rep.FollowUps)
			}
		})
	}
}

func TestDockerWSLWithoutSystemd(t *testing.T) {
	tests := []struct {
		name, before, after string
		exists, writes      bool
	}{
		{"no wsl.conf", "", "[boot]\nsystemd=true\n", false, true},
		{"other sections", "[automount]\nenabled=true\n", "[automount]\nenabled=true\n\n[boot]\nsystemd=true\n", true, true},
		{"already enabled, WSL not restarted yet", "[boot]\nsystemd=true\n", "[boot]\nsystemd=true\n", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newDockerHarness(t)
			h.sys.Facts.WSL, h.sys.Facts.Systemd = true, false
			if tc.exists {
				h.write(wslConf, tc.before)
			}
			rep := h.run(false)
			wantOutcome(t, rep, step.Failed)
			if !strings.Contains(rep.Detail, "restart WSL") {
				t.Errorf("detail = %q", rep.Detail)
			}
			if !slices.Equal(rep.FollowUps, []string{wslRestartFollowUp}) {
				t.Errorf("follow-ups = %q", rep.FollowUps)
			}
			if got, _ := h.read(wslConf); got != tc.after {
				t.Errorf("wsl.conf = %q, want %q", got, tc.after)
			}
			var want []string
			if tc.writes {
				want = []string{"root: install " + wslConf}
			}
			if got := h.changes(); !slices.Equal(got, want) {
				t.Errorf("changes = %q, want %q", got, want)
			}
			if h.fake.Count("dpkg-query")+h.fake.Count("systemctl") != 0 {
				t.Errorf("went past the systemd check: %q", h.fake.Lines())
			}
		})
	}
	t.Run("dry run", func(t *testing.T) {
		h := newDockerHarness(t)
		h.sys.Facts.WSL, h.sys.Facts.Systemd = true, false
		rep := h.run(true)
		wantOutcome(t, rep, step.Failed)
		if len(h.fake.Lines()) != 0 || len(rep.FollowUps) != 0 {
			t.Errorf("commands %q, follow-ups %q", h.fake.Lines(), rep.FollowUps)
		}
		if _, ok := h.read(wslConf); ok {
			t.Error("a dry run wrote wsl.conf")
		}
		if !slices.Contains(h.stages, "would enable systemd in "+wslConf) {
			t.Errorf("stages = %q", h.stages)
		}
	})
}

func TestDockerDryRun(t *testing.T) {
	t.Run("fresh machine", func(t *testing.T) {
		h := newDockerHarness(t)
		h.fresh()
		before := snapshot(t, h.root)
		rep := h.run(true)
		wantOutcome(t, rep, step.Done)
		if rep.Detail != "would change (dry run)" {
			t.Errorf("detail = %q", rep.Detail)
		}
		for _, c := range h.fake.Cmds() {
			if c.Root {
				t.Errorf("a dry run ran a root command: %s", systemtest.Line(c))
			}
		}
		if len(h.downloads) != 0 || len(rep.FollowUps) != 0 {
			t.Errorf("downloads %q, follow-ups %q", h.downloads, rep.FollowUps)
		}
		if after := snapshot(t, h.root); len(after) != len(before) {
			t.Errorf("a dry run wrote files: %v", after)
		}
		for _, want := range []string{
			"would add Docker's signing key to " + dockerKey,
			"would write " + dockerSources,
			"would install " + strings.Join(dockerPackages, " "),
			"would enable and start the docker service",
			"would create the docker group",
			"would add me to the docker group",
			"would let me use docker without sudo in this session",
			"would check that `docker info` works",
		} {
			if !slices.Contains(h.stages, want) {
				t.Errorf("missing stage %q in %q", want, h.stages)
			}
		}
	})
	t.Run("everything in place", func(t *testing.T) {
		h := newDockerHarness(t)
		rep := h.run(true)
		wantOutcome(t, rep, step.AlreadyDone)
		if h.fake.Count("root:") != 0 {
			t.Errorf("a dry run ran a root command: %q", h.fake.Lines())
		}
	})
}

func TestDockerInfoNeedsNoSystem(t *testing.T) {
	info := Docker{}.Info()
	if info.ID != "docker" || info.Title != "Docker Engine" || !slices.Equal(info.Requires, []string{"base"}) {
		t.Errorf("info = %+v", info)
	}
}

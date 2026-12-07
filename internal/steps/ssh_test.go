package steps

import (
	"context"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

const (
	testPubKey     = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIexisting me@example.com"
	githubHello    = "Hi me! You've successfully authenticated, but GitHub does not provide shell access.\n"
	githubNoAccess = "git@github.com: Permission denied (publickey).\n"
)

// sshHarness is a temp $HOME and a fake Exec. By default the machine is fully
// set up: openssh-client installed, the git identity is me / me@example.com,
// the key exists and GitHub accepts it. Tests change what they need.
type sshHarness struct {
	*zshHarness // for path, write, read, mkdir
	git         map[string]string
	stdin       map[string]string // clip command → what was piped into it
}

func newSSHHarness(t *testing.T) *sshHarness {
	h := &sshHarness{
		zshHarness: &zshHarness{t: t, home: t.TempDir(), fake: &systemtest.Exec{}},
		git:        map[string]string{"user.email": "me@example.com", "user.name": "Me"},
		stdin:      map[string]string{},
	}
	h.sys = system.New(system.Facts{User: "me", Home: h.home}, h.fake, t.TempDir())

	h.fake.On("dpkg-query", systemtest.Result{Stdout: "installed"})
	h.fake.OnFunc("git config --global --get", func(c system.Cmd) systemtest.Result {
		if v := h.git[c.Args[len(c.Args)-1]]; v != "" {
			return systemtest.Result{Stdout: v + "\n"}
		}
		return systemtest.Result{Err: "exit status 1"}
	})
	for _, k := range []string{"user.email", "user.name"} {
		h.fake.OnFunc("git config --global "+k, func(c system.Cmd) systemtest.Result {
			h.git[k] = c.Args[len(c.Args)-1]
			return systemtest.Result{}
		})
	}
	h.fake.OnFunc("ssh-keygen", func(c system.Cmd) systemtest.Result {
		email := c.Args[slices.Index(c.Args, "-C")+1]
		h.write(".ssh/id_ed25519", "private\n")
		h.write(".ssh/id_ed25519.pub", "ssh-ed25519 AAAAnew "+email+"\n")
		return systemtest.Result{}
	})
	h.fake.On("ssh -T", systemtest.Result{Err: "exit status 1", Stderr: githubHello})
	for _, clip := range clipCandidates {
		h.fake.OnFunc(clip, func(c system.Cmd) systemtest.Result {
			b, _ := io.ReadAll(c.Stdin)
			h.stdin[clip] = string(b)
			return systemtest.Result{}
		})
	}
	h.write(".ssh/id_ed25519", "private\n")
	h.write(".ssh/id_ed25519.pub", testPubKey+"\n")
	return h
}

func (h *sshHarness) runSSH(dryRun bool, opts map[string]string) step.Report {
	h.t.Helper()
	return SSH{h.sys}.Run(context.Background(), step.Env{DryRun: dryRun, Options: opts, Stage: func(m string) { h.stages = append(h.stages, m) }})
}

// sshChanges returns the commands that change the machine: everything but the
// read-only checks.
func (h *sshHarness) sshChanges() []string {
	var out []string
	for _, l := range h.fake.Lines() {
		if strings.HasPrefix(l, "dpkg-query") || strings.HasPrefix(l, "git config --global --get") {
			continue
		}
		out = append(out, strings.ReplaceAll(l, h.home, "~"))
	}
	return out
}

func identity(email, name string) map[string]string {
	return map[string]string{"email": email, "name": name}
}

func TestSSHAlreadyDone(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts map[string]string
	}{
		{"same values as flags", identity("me@example.com", "Me")},
		{"defaults from git config", identity("", "")},
		{"surrounding spaces", identity(" me@example.com ", "Me\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSSHHarness(t)
			rep := h.runSSH(false, tc.opts)
			wantOutcome(t, rep, step.AlreadyDone)
			if want := []string{"ssh -T -o StrictHostKeyChecking=accept-new -o BatchMode=yes git@github.com"}; !reflect.DeepEqual(h.sshChanges(), want) {
				t.Errorf("commands = %q, want only the GitHub check %q", h.sshChanges(), want)
			}
			if want := []string{testPubKey}; !reflect.DeepEqual(rep.Notes, want) {
				t.Errorf("notes = %q, want the public key %q", rep.Notes, want)
			}
			if len(rep.FollowUps) != 0 || len(rep.Warnings) != 0 {
				t.Errorf("follow-ups %q, warnings %q; want none (key is on GitHub)", rep.FollowUps, rep.Warnings)
			}
		})
	}
}

func TestSSHExistingKeyIsNeverRegenerated(t *testing.T) {
	h := newSSHHarness(t)
	h.git = map[string]string{}
	rep := h.runSSH(false, identity("new@example.com", "New Name"))
	wantOutcome(t, rep, step.Done)
	if n := h.fake.Count("ssh-keygen"); n != 0 {
		t.Errorf("ssh-keygen ran %d times with a key present", n)
	}
	if got, _ := h.read(".ssh/id_ed25519"); got != "private\n" {
		t.Errorf("private key changed: %q", got)
	}
	if want := []string{testPubKey}; !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes = %q, want the existing key %q", rep.Notes, want)
	}
	if want := map[string]string{"user.email": "new@example.com", "user.name": "New Name"}; !reflect.DeepEqual(h.git, want) {
		t.Errorf("git identity = %q, want %q", h.git, want)
	}
}

func TestSSHFreshMachine(t *testing.T) {
	h := newSSHHarness(t)
	os.RemoveAll(h.path(".ssh"))
	h.git = map[string]string{}
	h.fake.On("dpkg-query -W -f=${db:Status-Status} openssh-client", systemtest.Result{Err: "exit status 1"})
	h.fake.On("ssh -T", systemtest.Result{Err: "exit status 255", Stderr: githubNoAccess})

	rep := h.runSSH(false, identity("me@example.com", "Me Myself"))
	wantOutcome(t, rep, step.Done)
	want := []string{
		"root: apt-get update",
		"root: apt-get install -y --no-install-recommends openssh-client",
		"git config --global user.email me@example.com",
		"git config --global user.name Me Myself",
		"ssh-keygen -t ed25519 -C me@example.com -f ~/.ssh/id_ed25519 -N ",
		"ssh -T -o StrictHostKeyChecking=accept-new -o BatchMode=yes git@github.com",
	}
	if !reflect.DeepEqual(h.sshChanges(), want) {
		t.Errorf("commands =\n%q\nwant\n%q", h.sshChanges(), want)
	}
	if fi, err := os.Stat(h.path(".ssh")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("~/.ssh mode = %v (%v), want 0700", fi.Mode().Perm(), err)
	}
	if want := []string{"ssh-ed25519 AAAAnew me@example.com"}; !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes = %q, want the new key %q", rep.Notes, want)
	}
	if want := []string{"Paste your SSH key at https://github.com/settings/ssh/new"}; !reflect.DeepEqual(rep.FollowUps, want) {
		t.Errorf("follow-ups = %q, want %q", rep.FollowUps, want)
	}
}

func TestSSHExistingSSHDirGetsMode700(t *testing.T) {
	h := newSSHHarness(t)
	os.RemoveAll(h.path(".ssh"))
	if err := os.Mkdir(h.path(".ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantOutcome(t, h.runSSH(false, identity("", "")), step.Done)
	if fi, _ := os.Stat(h.path(".ssh")); fi.Mode().Perm() != 0o700 {
		t.Errorf("~/.ssh mode = %v, want 0700", fi.Mode().Perm())
	}
}

func TestSSHMissingIdentityFails(t *testing.T) {
	for _, tc := range []struct {
		name    string
		git     map[string]string
		opts    map[string]string
		missing string
	}{
		{"nothing anywhere", nil, identity("", ""), "no email or name"},
		{"no options at all", nil, nil, "no email or name"},
		{"no email", map[string]string{"user.name": "Me"}, identity("", ""), "no email "},
		{"no name", nil, identity("me@example.com", "  "), "no name "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSSHHarness(t)
			h.git = tc.git
			rep := h.runSSH(false, tc.opts)
			wantOutcome(t, rep, step.Failed)
			if !strings.Contains(rep.Detail, tc.missing) || !strings.Contains(rep.Detail, "pass --ssh-email/--ssh-name") {
				t.Errorf("detail = %q, want %q and the flag hint", rep.Detail, tc.missing)
			}
			if got := h.sshChanges(); len(got) != 0 {
				t.Errorf("commands after a missing identity: %q", got)
			}
		})
	}
}

func TestSSHGitHubCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reply  systemtest.Result
		onHub  bool
		reason string
	}{
		{"authenticated, exit 1", systemtest.Result{Err: "exit status 1", Stderr: githubHello}, true, ""},
		{"authenticated, exit 0", systemtest.Result{Stderr: githubHello}, true, ""},
		{"key not on GitHub", systemtest.Result{Err: "exit status 255", Stderr: githubNoAccess}, false, ""},
		{"text on stdout only", systemtest.Result{Err: "exit status 1", Stdout: githubHello}, false, "only stderr counts"},
		{"network down", systemtest.Result{Err: "exit status 255", Stderr: "ssh: Could not resolve hostname github.com\n"}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSSHHarness(t)
			h.fake.On("ssh -T", tc.reply)
			rep := h.runSSH(false, identity("", ""))
			wantOutcome(t, rep, step.AlreadyDone)
			if got := len(rep.FollowUps) == 0; got != tc.onHub {
				t.Errorf("follow-ups = %q, want none = %v %s", rep.FollowUps, tc.onHub, tc.reason)
			}
		})
	}
}

// deadlineExec records the deadline of each command's context.
type deadlineExec struct {
	system.Exec
	deadlines map[string]time.Duration
}

func (d *deadlineExec) Run(ctx context.Context, c system.Cmd) (system.Output, error) {
	if dl, ok := ctx.Deadline(); ok {
		d.deadlines[c.Name] = time.Until(dl)
	}
	return d.Exec.Run(ctx, c)
}

func TestSSHGitHubCheckHasTimeout(t *testing.T) {
	h := newSSHHarness(t)
	d := &deadlineExec{Exec: h.fake, deadlines: map[string]time.Duration{}}
	h.sys.Exec = d
	h.runSSH(false, identity("", ""))
	if got := d.deadlines["ssh"]; got <= 0 || got > githubCheckTimeout {
		t.Errorf("ssh -T deadline in %v, want within %v", got, githubCheckTimeout)
	}
	if _, ok := d.deadlines["git"]; ok {
		t.Error("git config got a deadline; only the GitHub check should")
	}
}

func TestSSHClipboard(t *testing.T) {
	const pasteHere = "Paste your SSH key at https://github.com/settings/ssh/new"
	for _, tc := range []struct {
		name     string
		wsl      bool
		fail     []string // clip commands that fail
		tried    []string
		followUp string
		warning  bool
	}{
		{"no WSL", false, nil, nil, pasteHere, false},
		{"clip.exe on PATH", true, nil, clipCandidates[:1], pasteHere + " (it's on your clipboard)", false},
		{"clip.exe from /mnt/c", true, clipCandidates[:1], clipCandidates, pasteHere + " (it's on your clipboard)", false},
		{"no clip.exe", true, clipCandidates, clipCandidates, pasteHere, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSSHHarness(t)
			h.sys.Facts.WSL = tc.wsl
			h.fake.On("ssh -T", systemtest.Result{Err: "exit status 255", Stderr: githubNoAccess})
			for _, c := range tc.fail {
				h.fake.On(c, systemtest.Result{Err: "exec: not found"})
			}
			rep := h.runSSH(false, identity("", ""))
			wantOutcome(t, rep, step.AlreadyDone)

			var tried []string
			for _, c := range h.fake.Cmds() {
				if strings.Contains(c.Name, "clip.exe") {
					tried = append(tried, c.Name)
				}
			}
			if !reflect.DeepEqual(tried, tc.tried) {
				t.Errorf("clip commands = %q, want %q", tried, tc.tried)
			}
			if tc.wsl && len(tc.fail) < len(clipCandidates) {
				if got := h.stdin[tried[len(tried)-1]]; got != testPubKey {
					t.Errorf("clipboard got %q, want the public key", got)
				}
			}
			if want := []string{tc.followUp}; !reflect.DeepEqual(rep.FollowUps, want) {
				t.Errorf("follow-ups = %q, want %q", rep.FollowUps, want)
			}
			if got := len(rep.Warnings) == 1; got != tc.warning {
				t.Errorf("warnings = %q, want a clipboard Warning = %v", rep.Warnings, tc.warning)
			}
		})
	}
}

func TestSSHFailures(t *testing.T) {
	for _, tc := range []struct {
		name, cmd string
	}{
		{"apt", "root: apt-get install"},
		{"git config", "git config --global user.email"},
		{"ssh-keygen", "ssh-keygen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSSHHarness(t)
			os.RemoveAll(h.path(".ssh"))
			h.git = map[string]string{}
			h.fake.On("dpkg-query -W -f=${db:Status-Status} openssh-client", systemtest.Result{Err: "exit status 1"})
			h.fake.On(tc.cmd, systemtest.Result{Err: "exit status 1", Stderr: "boom"})
			rep := h.runSSH(false, identity("me@example.com", "Me"))
			wantOutcome(t, rep, step.Failed)
			if !strings.Contains(rep.Detail, "boom") {
				t.Errorf("detail = %q, want the stderr", rep.Detail)
			}
			if n := h.fake.Count("ssh -T"); n != 0 {
				t.Error("GitHub check ran after a failure")
			}
		})
	}
}

func TestSSHMissingPublicKeyIsWarning(t *testing.T) {
	h := newSSHHarness(t)
	os.Remove(h.path(".ssh/id_ed25519.pub"))
	rep := h.runSSH(false, identity("", ""))
	wantOutcome(t, rep, step.AlreadyDone)
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "id_ed25519.pub") {
		t.Errorf("warnings = %q, want one about the public key", rep.Warnings)
	}
	if n := h.fake.Count("ssh-keygen"); n != 0 {
		t.Error("ssh-keygen ran with a private key present")
	}
}

func TestSSHCancelled(t *testing.T) {
	h := newSSHHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	h.fake.OnFunc("ssh -T", func(system.Cmd) systemtest.Result {
		cancel()
		return systemtest.Result{Err: "signal: killed"}
	})
	rep := SSH{h.sys}.Run(ctx, step.Env{Options: identity("", "")})
	wantOutcome(t, rep, step.Failed)
	if len(rep.FollowUps) != 0 {
		t.Errorf("follow-ups after a cancel: %q", rep.FollowUps)
	}
}

func TestSSHDryRun(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fresh   bool
		outcome step.Outcome
	}{
		{"fresh machine", true, step.Done},
		{"key present", false, step.AlreadyDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSSHHarness(t)
			h.sys.Facts.WSL = true
			if tc.fresh {
				os.RemoveAll(h.path(".ssh"))
				h.git = map[string]string{}
				h.fake.On("dpkg-query", systemtest.Result{Err: "exit status 1"})
			}
			before := snapshot(t, h.home)
			gitBefore := len(h.git)
			rep := h.runSSH(true, identity("me@example.com", "Me"))
			wantOutcome(t, rep, tc.outcome)
			if got := h.sshChanges(); len(got) != 0 {
				t.Errorf("a dry run ran %q", got)
			}
			if after := snapshot(t, h.home); !reflect.DeepEqual(before, after) {
				t.Errorf("a dry run changed $HOME:\nbefore %q\nafter  %q", before, after)
			}
			if len(h.git) != gitBefore {
				t.Errorf("a dry run changed the git identity: %q", h.git)
			}
			if len(rep.FollowUps) != 0 {
				t.Errorf("follow-ups in a dry run: %q", rep.FollowUps)
			}
			if !slices.ContainsFunc(h.stages, func(s string) bool { return strings.HasPrefix(s, "would ") }) {
				t.Errorf("stages %q say nothing about what would happen", h.stages)
			}
		})
	}
}

func TestSSHInfoNeedsNoSystem(t *testing.T) {
	info := SSH{}.Info()
	if info.ID != "ssh" || len(info.Options) != 2 {
		t.Fatalf("info = %+v", info)
	}
	for _, o := range info.Options {
		if o.Default != "" {
			t.Errorf("option %s has a static Default %q; it must come from git config at Run time", o.Key, o.Default)
		}
	}
}

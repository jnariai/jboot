package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

const (
	// githubCheckTimeout bounds `ssh -T git@github.com`.
	githubCheckTimeout = 15 * time.Second
	githubNewKeyURL    = "https://github.com/settings/ssh/new"
	// githubAuthenticated is what GitHub writes to stderr when the key is
	// already on an account; ssh still exits 1 because there is no shell.
	githubAuthenticated = "successfully authenticated"
)

// clipCandidates are tried in order to copy the public key on WSL: clip.exe on
// PATH (WSL interop usually adds it), then its usual Windows location.
var clipCandidates = []string{"clip.exe", "/mnt/c/Windows/System32/clip.exe"}

// SSH is the SSH key Step: git identity, an ed25519 key, the public key shown
// and copied to the clipboard, and a check against GitHub.
type SSH struct{ sys *system.System }

func (SSH) Info() step.Info {
	return step.Info{
		ID:          "ssh",
		Title:       "SSH key",
		Description: "ed25519 key and git identity, ready for GitHub",
		Requires:    []string{"base"}, Group: groupGit,
		// The defaults come from git config at Run time (see Defaults), so
		// Info never touches the System.
		Options: []step.Option{
			{Key: "email", Question: "Email for git and your SSH key", Kind: step.KindString, Flag: "--ssh-email", Required: true},
			{Key: "name", Question: "Name for git commits", Kind: step.KindString, Flag: "--ssh-name", Required: true},
		},
	}
}

// Defaults returns the email and name Options' defaults: the current
// `git config --global user.email` / `user.name`, empty when unset.
func (s SSH) Defaults(ctx context.Context) map[string]string {
	return map[string]string{
		"email": s.gitConfig(ctx, "user.email"),
		"name":  s.gitConfig(ctx, "user.name"),
	}
}

func (s SSH) gitConfig(ctx context.Context, key string) string {
	// Exit status 1 means the key is unset: that is an empty value.
	out, _ := s.sys.Run(ctx, "git", "config", "--global", "--get", key)
	return strings.TrimSpace(out.Stdout)
}

func (s SSH) keyPath() string { return s.sys.Path(".ssh", "id_ed25519") }

func (s SSH) Run(ctx context.Context, env step.Env) step.Report {
	t := newTracker(env)
	t.stage("checking the git identity")
	current := s.Defaults(ctx)
	want := map[string]string{}
	var missing []string
	for _, k := range []string{"email", "name"} {
		want[k] = strings.TrimSpace(env.Options[k])
		if want[k] == "" {
			want[k] = current[k]
		}
		if want[k] == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return t.done(fmt.Errorf("no %s for git and the SSH key; pass --ssh-email/--ssh-name", strings.Join(missing, " or ")))
	}

	if err := s.pkg(ctx, t); err != nil {
		return t.done(err)
	}
	if err := s.identity(ctx, t, current, want); err != nil {
		return t.done(err)
	}
	if err := s.key(ctx, t, want["email"]); err != nil {
		return t.done(err)
	}

	pub, err := os.ReadFile(s.keyPath() + ".pub")
	switch {
	case errors.Is(err, os.ErrNotExist) && env.DryRun:
		t.stage("would show the public key and check it on GitHub")
		return t.done(nil)
	case err != nil:
		t.warn("couldn't read ~/.ssh/id_ed25519.pub: " + err.Error())
		return t.done(nil)
	}
	key := strings.TrimSpace(string(pub))
	t.note(key) // stage 3: shown under the Step in the Summary

	copied := s.clipboard(ctx, t, key)
	if env.DryRun {
		// The check writes github.com to ~/.ssh/known_hosts.
		t.stage("would check whether the key is on GitHub")
		return t.done(nil)
	}
	if s.onGitHub(ctx, t) {
		t.stage("the key is already on GitHub")
	} else if ctx.Err() == nil {
		msg := "Paste your SSH key at " + githubNewKeyURL
		if copied {
			msg += " (it's on your clipboard)"
		}
		t.followUp(msg)
	}
	return t.done(ctx.Err())
}

// pkg installs openssh-client, which provides ssh and ssh-keygen.
func (s SSH) pkg(ctx context.Context, t *tracker) error {
	t.stage("checking openssh-client")
	if len(s.sys.MissingPackages(ctx, "openssh-client")) == 0 {
		return nil
	}
	return t.do("install openssh-client", func() error { return s.sys.AptInstall(ctx, "openssh-client") })
}

// identity is stage 1: set the global git email and name where they differ.
func (s SSH) identity(ctx context.Context, t *tracker, current, want map[string]string) error {
	for _, k := range []string{"email", "name"} {
		if current[k] == want[k] {
			continue
		}
		err := t.do(fmt.Sprintf("set git user.%s to %s", k, want[k]), func() error {
			_, err := s.sys.Run(ctx, "git", "config", "--global", "user."+k, want[k])
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// key is stage 2: create ~/.ssh/id_ed25519 without a passphrase unless it
// exists. An existing key is never touched.
func (s SSH) key(ctx context.Context, t *tracker, email string) error {
	path := s.keyPath()
	if exists(path) {
		t.stage("keeping your existing ~/.ssh/id_ed25519")
		return nil
	}
	return t.do("create an ed25519 key in ~/.ssh/id_ed25519", func() error {
		dir := s.sys.Path(".ssh")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
		_, err := s.sys.Run(ctx, "ssh-keygen", "-t", "ed25519", "-C", email, "-f", path, "-N", "")
		return err
	})
}

// clipboard is stage 4: on WSL, pipe the public key into clip.exe. It changes
// nothing on the machine, so it never counts as a change; a failure is a
// Warning. It reports whether the key is on the clipboard.
func (s SSH) clipboard(ctx context.Context, t *tracker, key string) bool {
	if !s.sys.Facts.WSL {
		return false
	}
	if t.env.DryRun {
		t.stage("would copy the public key to the Windows clipboard")
		return false
	}
	t.stage("copying the public key to the Windows clipboard")
	for _, clip := range clipCandidates {
		if _, err := s.sys.Exec.Run(ctx, system.Cmd{Name: clip, Stdin: strings.NewReader(key)}); err == nil {
			return true
		}
	}
	t.warn("couldn't copy the public key to the Windows clipboard (clip.exe failed); copy it from above")
	return false
}

// onGitHub is stage 5: whether GitHub accepts the key. ssh exits 1 even on
// success, so only the reply on stderr counts; any failure just means no.
func (s SSH) onGitHub(ctx context.Context, t *tracker) bool {
	t.stage("checking whether the key is on GitHub")
	ctx, cancel := context.WithTimeout(ctx, githubCheckTimeout)
	defer cancel()
	out, _ := s.sys.Run(ctx, "ssh", "-T",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "BatchMode=yes",
		"git@github.com")
	return strings.Contains(out.Stderr, githubAuthenticated)
}

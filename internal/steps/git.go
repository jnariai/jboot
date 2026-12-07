package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

const (
	gitCoreKey     = "/etc/apt/keyrings/git-core.asc"
	gitCoreSources = "/etc/apt/sources.list.d/git-core.sources"
	// gitCoreFingerprint is the signing key of the git-core PPA, as
	// https://api.launchpad.net/1.0/~git-core/+archive/ubuntu/ppa gives it
	// (signing_key_fingerprint).
	gitCoreFingerprint = "F911AB184317630C59970973E363C90F8F1B6217"
	gitCoreKeyURL      = "https://keyserver.ubuntu.com/pks/lookup?op=get&search=0x" + gitCoreFingerprint
	gitCoreURI         = "https://ppa.launchpadcontent.net/git-core/ppa/ubuntu"

	gitDistroNote = "the git-core PPA is only for Ubuntu, so this is your distribution's git"
)

// Git is the git Step: the latest stable git from the git-core PPA on
// Ubuntu, and the distribution's git elsewhere. Base already
// installs git; this Step keeps it current.
type Git struct {
	sys *system.System
	// root is prepended to every /etc path the Step reads; "" means "/".
	// Tests point it at a temp dir.
	root string
}

func (Git) Info() step.Info {
	return step.Info{
		ID: "git", Title: "git", Requires: []string{"base"}, Group: groupGit,
		Description: "latest stable git (git-core PPA on Ubuntu)",
	}
}

func (g Git) Run(ctx context.Context, env step.Env) step.Report {
	t := newTracker(env)
	f := g.sys.Facts
	if f.OSID != "ubuntu" {
		t.stage("checking git")
		if missing := g.sys.MissingPackages(ctx, "git"); len(missing) > 0 {
			if err := t.do("install git", func() error { return g.sys.AptInstall(ctx, "git") }); err != nil {
				return t.done(err)
			}
		}
		t.note(gitDistroNote)
		return t.done(nil)
	}
	if f.Codename == "" {
		return t.done(errors.New("couldn't find the release codename (VERSION_CODENAME) in /etc/os-release"))
	}
	repoChanged, err := aptRepo{
		name: "the git-core PPA's", key: gitCoreKey, keyURL: gitCoreKeyURL,
		sources: gitCoreSources, content: gitCoreSourcesFile(f.Codename),
	}.ensure(ctx, t, g.sys, g.root)
	if err != nil {
		return t.done(err)
	}
	return t.done(g.upgrade(ctx, t, repoChanged))
}

// upgrade installs the newest git apt knows of. The lists are refreshed only
// when the PPA was just added; otherwise a Run that finds nothing to do needs
// no root at all.
func (g Git) upgrade(ctx context.Context, t *tracker, repoChanged bool) error {
	t.stage("checking for a newer git")
	if repoChanged {
		if t.env.DryRun {
			t.stage("would install the newest git from the PPA")
			return nil
		}
		if err := g.sys.AptUpdate(ctx); err != nil {
			return err
		}
	}
	out, err := g.sys.Exec.Run(ctx, system.Cmd{Name: "apt-cache", Args: []string{"policy", "git"}, Env: []string{"LC_ALL=C"}})
	if err != nil {
		return fmt.Errorf("apt-cache policy git: %w", err)
	}
	installed, candidate := aptPolicy(out.Stdout)
	if candidate == "" || candidate == "(none)" {
		return errors.New("apt has no git package to install")
	}
	if installed == candidate {
		return nil
	}
	msg := "upgrade git to " + candidate
	if installed == "" || installed == "(none)" {
		msg = "install git " + candidate
	}
	// apt-get install upgrades a package that is already installed.
	return t.do(msg, func() error { return g.sys.AptInstall(ctx, "git") })
}

// gitCoreSourcesFile is /etc/apt/sources.list.d/git-core.sources.
func gitCoreSourcesFile(codename string) string {
	return deb822(gitCoreURI, codename, "main", "", gitCoreKey)
}

// aptPolicy reads the Installed and Candidate versions from
// `LC_ALL=C apt-cache policy <pkg>`.
func aptPolicy(out string) (installed, candidate string) {
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch key {
		case "Installed":
			installed = strings.TrimSpace(value)
		case "Candidate":
			candidate = strings.TrimSpace(value)
		}
	}
	return installed, candidate
}

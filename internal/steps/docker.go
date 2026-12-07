package steps

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

const (
	wslConf       = "/etc/wsl.conf"
	dockerKey     = "/etc/apt/keyrings/docker.asc"
	dockerSources = "/etc/apt/sources.list.d/docker.sources"
	dockerSocket  = "/var/run/docker.sock"

	wslRestartFollowUp = "Run `wsl --shutdown` in Windows, then run jboot again to finish Docker"
	dockerGroupFollow  = "Open a new terminal (or run `newgrp docker`) to use docker without sudo"
	dockerAccessWarn   = "couldn't give you access to the docker socket for this session"
	dockerAccessNote   = "docker works without sudo now, in this terminal and new ones"
)

var dockerPackages = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}

// Docker is the Docker Engine Step: Docker's official apt repository, its
// packages, the systemd service and the docker group.
type Docker struct {
	sys *system.System
	// root is prepended to every /etc path the Step reads; "" means "/".
	// Tests point it at a temp dir.
	root string
	// uid is who should own ~/.docker; nil means os.Getuid. Tests fake it.
	uid func() int
}

func (Docker) Info() step.Info {
	return step.Info{
		ID: "docker", Title: "Docker Engine", Requires: []string{"base"}, Group: groupDocker,
		Description: "from Docker's official apt repository",
	}
}

// etc returns where an absolute system path is read and written.
func (d Docker) etc(path string) string { return filepath.Join(d.root, path) }

func (d Docker) Run(ctx context.Context, env step.Env) step.Report {
	t := newTracker(env)
	f := d.sys.Facts
	if f.OSID != "ubuntu" && f.OSID != "debian" {
		return t.done(fmt.Errorf("only Debian and Ubuntu are supported (Docker's apt repository has nothing for %q)", f.OSID))
	}
	if !f.Systemd {
		if !f.WSL {
			return t.done(errors.New("systemd isn't running here, and Docker needs it"))
		}
		return t.done(d.enableWSLSystemd(ctx, t))
	}
	if f.Codename == "" {
		return t.done(errors.New("couldn't find the release codename (VERSION_CODENAME) in /etc/os-release"))
	}

	for _, stage := range []func(context.Context, *tracker) error{d.repository, d.packages, d.service, d.group, d.access, d.dotDocker} {
		if err := stage(ctx, t); err != nil {
			return t.done(err)
		}
	}
	if env.DryRun {
		t.stage("would check that `docker info` works")
		return t.done(nil)
	}
	t.stage("checking that `docker info` works")
	if _, err := d.sys.RunRoot(ctx, "docker", "info"); err != nil {
		return t.done(fmt.Errorf("docker info: %w", err))
	}
	return t.done(nil)
}

// enableWSLSystemd is stage 2: turn systemd on in /etc/wsl.conf. Docker can't
// be finished in this Run either way, so it always returns an error.
func (d Docker) enableWSLSystemd(ctx context.Context, t *tracker) error {
	t.stage("checking systemd in " + wslConf)
	old, err := readOptional(d.etc(wslConf))
	if err != nil {
		return err
	}
	if merged := mergeWSLConf(old); merged != old {
		if err := t.do("enable systemd in "+wslConf, func() error {
			return d.sys.WriteRootFile(ctx, d.etc(wslConf), merged, "0644")
		}); err != nil {
			return err
		}
	}
	if !t.env.DryRun {
		t.followUp(wslRestartFollowUp)
	}
	return errors.New("systemd isn't running yet; restart WSL to finish Docker")
}

// repository is stage 3: Docker's signing key and the deb822 sources file.
func (d Docker) repository(ctx context.Context, t *tracker) error {
	f := d.sys.Facts
	_, err := aptRepo{
		name: "Docker's", key: dockerKey, keyURL: dockerKeyURL(f.OSID),
		sources: dockerSources, content: dockerSourcesFile(f.OSID, f.Codename, f.Arch),
	}.ensure(ctx, t, d.sys, d.root)
	return err
}

// packages is stage 4.
func (d Docker) packages(ctx context.Context, t *tracker) error {
	t.stage("checking the Docker packages")
	missing := d.sys.MissingPackages(ctx, dockerPackages...)
	if len(missing) == 0 {
		return nil
	}
	return t.do("install "+strings.Join(missing, " "), func() error {
		return d.sys.AptInstall(ctx, missing...)
	})
}

// service is stage 5: the docker service enabled at boot and running.
func (d Docker) service(ctx context.Context, t *tracker) error {
	t.stage("checking the docker service")
	enabled, _ := d.sys.Run(ctx, "systemctl", "is-enabled", "docker")
	active, _ := d.sys.Run(ctx, "systemctl", "is-active", "docker")
	if strings.TrimSpace(enabled.Stdout) == "enabled" && strings.TrimSpace(active.Stdout) == "active" {
		return nil
	}
	return t.do("enable and start the docker service", func() error {
		_, err := d.sys.RunRoot(ctx, "systemctl", "enable", "--now", "docker")
		return err
	})
}

// group is stage 6: the docker group exists (docker-ce creates it, so
// groupadd is a fallback) and the user is in it. Root (only allowed in a
// container) needs no group.
func (d Docker) group(ctx context.Context, t *tracker) error {
	if d.sys.Facts.Root {
		return nil
	}
	user := d.sys.Facts.User
	t.stage("checking the docker group")
	if _, err := d.sys.Run(ctx, "getent", "group", "docker"); err != nil {
		if err := t.do("create the docker group", func() error {
			_, err := d.sys.RunRoot(ctx, "groupadd", "docker")
			return err
		}); err != nil {
			return err
		}
	}
	// `id -nG <user>` reads the group database, so it sees a change made
	// earlier even though this process's groups don't.
	out, _ := d.sys.Run(ctx, "id", "-nG", user)
	if slices.Contains(strings.Fields(out.Stdout), "docker") {
		return nil
	}
	return t.do("add "+user+" to the docker group", func() error {
		_, err := d.sys.RunRoot(ctx, "usermod", "-aG", "docker", user)
		return err
	})
}

// access is stage 7: docker works without sudo right now. A group change
// only reaches new login sessions, so until then the user gets an ACL on
// the socket. The daemon recreates the socket when it restarts, which drops
// the ACL, but by then the group applies. A failure here is only a Warning.
func (d Docker) access(ctx context.Context, t *tracker) error {
	if d.sys.Facts.Root {
		return nil
	}
	user := d.sys.Facts.User
	t.stage("checking that docker works without sudo")
	if _, err := d.sys.Run(ctx, "docker", "info"); err == nil {
		return nil
	}
	needACL := len(d.sys.MissingPackages(ctx, "acl")) > 0
	ok := t.attempt("let "+user+" use docker without sudo in this session", dockerAccessWarn, func() error {
		if needACL {
			if err := d.sys.AptInstall(ctx, "acl"); err != nil {
				return err
			}
		}
		if _, err := d.sys.RunRoot(ctx, "setfacl", "-m", "u:"+user+":rw", dockerSocket); err != nil {
			return err
		}
		_, err := d.sys.Run(ctx, "docker", "info")
		return err
	})
	switch {
	case t.env.DryRun:
	case ok:
		t.note(dockerAccessNote)
	default:
		t.followUp(dockerGroupFollow)
	}
	return nil
}

// dotDocker is stage 8: ~/.docker belongs to the user. A `sudo docker …`
// run before the group was set up leaves it owned by root, and then the
// docker CLI can't write its config.
func (d Docker) dotDocker(ctx context.Context, t *tracker) error {
	home := d.sys.Facts.Home
	if d.sys.Facts.Root || home == "" {
		return nil
	}
	dir := filepath.Join(home, ".docker")
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	t.stage("checking who owns ~/.docker")
	uid := os.Getuid
	if d.uid != nil {
		uid = d.uid
	}
	if !foreignOwned(dir, uint32(uid())) {
		return nil
	}
	user := d.sys.Facts.User
	return t.do("give ~/.docker back to "+user, func() error {
		_, err := d.sys.RunRoot(ctx, "chown", "-R", user+":", dir)
		return err
	})
}

// foreignOwned reports whether anything under dir is owned by someone other
// than uid. Something that can't be read counts as foreign.
func foreignOwned(dir string, uid uint32) bool {
	foreign := false
	_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			foreign = true
			return fs.SkipAll
		}
		info, err := e.Info()
		if err != nil {
			foreign = true
			return fs.SkipAll
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
			foreign = true
			return fs.SkipAll
		}
		return nil
	})
	return foreign
}

func dockerKeyURL(osID string) string {
	return "https://download.docker.com/linux/" + osID + "/gpg"
}

// dockerSourcesFile is /etc/apt/sources.list.d/docker.sources as Docker's
// install guide writes it, in deb822 format.
func dockerSourcesFile(osID, codename, arch string) string {
	return deb822("https://download.docker.com/linux/"+osID, codename, "stable", arch, dockerKey)
}

// mergeWSLConf returns wsl.conf content with systemd=true in its [boot]
// section. Other sections, keys and comments are kept as they are. A
// systemd key that is already true is left untouched.
func mergeWSLConf(conf string) string {
	lines := strings.Split(conf, "\n")
	inBoot, bootAt, found := false, -1, false
	for i, line := range lines {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") {
			inBoot = strings.EqualFold(s, "[boot]")
			if inBoot && bootAt < 0 {
				bootAt = i
			}
			continue
		}
		if !inBoot || strings.HasPrefix(s, "#") || strings.HasPrefix(s, ";") {
			continue
		}
		key, value, ok := strings.Cut(s, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "systemd") {
			continue
		}
		found = true
		if v, _, _ := strings.Cut(value, "#"); !strings.EqualFold(strings.TrimSpace(v), "true") {
			lines[i] = "systemd=true"
		}
	}
	switch {
	case found:
	case bootAt >= 0:
		lines = slices.Insert(lines, bootAt+1, "systemd=true")
	default:
		body := strings.TrimRight(conf, "\n")
		if body != "" {
			body += "\n\n"
		}
		return body + "[boot]\nsystemd=true\n"
	}
	return strings.Join(lines, "\n")
}

// readOptional reads a file; a missing file is empty.
func readOptional(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

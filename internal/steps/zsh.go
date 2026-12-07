package steps

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

// ManagedConfig is the template written to ~/.zshrc.
//
//go:embed zshrc
var ManagedConfig string

const (
	ohMyZshInstaller  = "https://raw.githubusercontent.com/ohmyzsh/ohmyzsh/master/tools/install.sh"
	starshipInstaller = "https://starship.rs/install.sh"
)

// zshPlugins are cloned from github.com/zsh-users into Oh My Zsh's custom
// plugins directory.
var zshPlugins = []string{"zsh-autosuggestions", "zsh-syntax-highlighting", "zsh-completions"}

// Zsh is the zsh Step: zsh, Oh My Zsh, plugins, Starship, the Prompt config,
// the Managed config and the Default shell.
type Zsh struct {
	sys *system.System
	// now stamps Backups; nil means time.Now.
	now func() time.Time
}

func (Zsh) Info() step.Info {
	return step.Info{
		ID:          "zsh",
		Title:       "zsh",
		Description: "zsh with Oh My Zsh, autosuggestions, syntax highlighting and the Starship prompt",
		Requires:    []string{"base"},
		Options: []step.Option{
			{Key: "nerd-font", Question: "Does your terminal use a Nerd Font?", Kind: step.KindBool, Default: "true", Flag: "--zsh-no-nerd-font"},
			{Key: "chsh", Question: "Make zsh your Default shell?", Kind: step.KindBool, Default: "true", Flag: "--zsh-no-chsh"},
		},
	}
}

func (z Zsh) Run(ctx context.Context, env step.Env) step.Report {
	t := newTracker(env)
	nerdFont := env.Options["nerd-font"] != "false"
	// The Oh My Zsh installer writes its own ~/.zshrc when there is none. That
	// file is not the user's config, so it is replaced without a Backup.
	hadZshrc := exists(z.sys.Path(".zshrc"))

	for _, stage := range []func(context.Context, *tracker) error{
		z.pkg,
		z.ohMyZsh,
		z.plugins,
		z.starship,
		func(ctx context.Context, t *tracker) error { return z.promptConfig(ctx, t, nerdFont) },
		func(_ context.Context, t *tracker) error { return z.managedConfig(t, hadZshrc) },
		func(ctx context.Context, t *tracker) error {
			z.defaultShell(ctx, t, env.Options["chsh"] != "false")
			return nil
		},
	} {
		if err := stage(ctx, t); err != nil {
			return t.done(err)
		}
	}
	if t.changed && !env.DryRun {
		t.followUp("Open a new terminal to start using zsh")
		if nerdFont {
			t.followUp("Set a Nerd Font (e.g. JetBrainsMono Nerd Font) in your terminal app; on WSL that's Windows Terminal")
		}
	}
	return t.done(nil)
}

// pkg is stage 1: the zsh package.
func (z Zsh) pkg(ctx context.Context, t *tracker) error {
	t.stage("checking zsh")
	if len(z.sys.MissingPackages(ctx, "zsh")) == 0 {
		return nil
	}
	return t.do("install zsh", func() error { return z.sys.AptInstall(ctx, "zsh") })
}

// ohMyZsh is stage 2: install Oh My Zsh unless present; it updates itself.
func (z Zsh) ohMyZsh(ctx context.Context, t *tracker) error {
	dir := z.sys.Path(".oh-my-zsh")
	if exists(dir) {
		t.stage("Oh My Zsh already installed (it updates itself)")
		return nil
	}
	return t.do("install Oh My Zsh", func() error {
		script, err := z.sys.Download(ctx, ohMyZshInstaller)
		if err != nil {
			return err
		}
		_, err = z.sys.Exec.Run(ctx, system.Cmd{
			Name: "sh", Args: []string{script, "--unattended"},
			Env: []string{"RUNZSH=no", "CHSH=no", "KEEP_ZSHRC=yes", "ZSH=" + dir},
		})
		return err
	})
}

// customPlugins is ${ZSH_CUSTOM:-~/.oh-my-zsh/custom}/plugins.
func (z Zsh) customPlugins() string {
	custom := os.Getenv("ZSH_CUSTOM")
	if custom == "" {
		custom = z.sys.Path(".oh-my-zsh", "custom")
	}
	return filepath.Join(custom, "plugins")
}

// plugins is stage 3: clone missing plugins, fast-forward present ones. A
// failed pull is a Warning; "changed" means HEAD moved.
func (z Zsh) plugins(ctx context.Context, t *tracker) error {
	gitEnv := []string{"GIT_TERMINAL_PROMPT=0"}
	for _, name := range zshPlugins {
		dir := filepath.Join(z.customPlugins(), name)
		if !exists(dir) {
			err := t.do("clone "+name, func() error {
				_, err := z.sys.Exec.Run(ctx, system.Cmd{Name: "git", Args: []string{"clone", "--depth", "1", "https://github.com/zsh-users/" + name, dir}, Env: gitEnv})
				return err
			})
			if err != nil {
				return err
			}
			continue
		}
		head := func() string {
			out, _ := z.sys.Exec.Run(ctx, system.Cmd{Name: "git", Args: []string{"-C", dir, "rev-parse", "HEAD"}, Env: gitEnv})
			return strings.TrimSpace(out.Stdout)
		}
		err := t.try("update "+name, func() (bool, error) {
			before := head()
			if _, err := z.sys.Exec.Run(ctx, system.Cmd{Name: "git", Args: []string{"-C", dir, "pull", "--ff-only"}, Env: gitEnv}); err != nil {
				if ctx.Err() != nil {
					return false, err
				}
				t.warn(fmt.Sprintf("couldn't update the %s plugin (git pull --ff-only failed); see the log", name))
				return false, nil
			}
			return head() != before, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (z Zsh) starshipBin() string { return z.sys.Path(".local", "bin", "starship") }

// starshipVersion returns `starship --version`, or ok=false if it doesn't run.
func (z Zsh) starshipVersion(ctx context.Context) (version string, ok bool) {
	out, err := z.sys.Run(ctx, z.starshipBin(), "--version")
	return strings.TrimSpace(out.Stdout), err == nil
}

// starship is stage 4: run the official installer into ~/.local/bin, so a
// re-run updates it. "Changed" means `starship --version` differs.
func (z Zsh) starship(ctx context.Context, t *tracker) error {
	t.stage("checking Starship")
	before, installed := z.starshipVersion(ctx)
	install := func() error {
		bin := filepath.Dir(z.starshipBin())
		if err := os.MkdirAll(bin, 0o755); err != nil {
			return err
		}
		script, err := z.sys.Download(ctx, starshipInstaller)
		if err != nil {
			return err
		}
		_, err = z.sys.Run(ctx, "sh", script, "-y", "-b", bin)
		return err
	}
	if !installed {
		return t.do("install Starship", install)
	}
	return t.try("update Starship", func() (bool, error) {
		if err := install(); err != nil {
			return false, err
		}
		after, _ := z.starshipVersion(ctx)
		return after != before, nil
	})
}

// promptConfig is stage 5: ~/.config/starship.toml belongs to the user once it
// exists. Without a Nerd Font, write the plain-text-symbols preset.
func (z Zsh) promptConfig(ctx context.Context, t *tracker, nerdFont bool) error {
	path := z.sys.Path(".config", "starship.toml")
	switch {
	case exists(path):
		t.stage("keeping your existing ~/.config/starship.toml")
		return nil
	case nerdFont:
		return nil // Starship's defaults use Nerd Font glyphs.
	}
	return t.do("write the plain-text-symbols preset to ~/.config/starship.toml", func() error {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		_, err := z.sys.Run(ctx, z.starshipBin(), "preset", "plain-text-symbols", "-o", path)
		return err
	})
}

// managedConfig is stage 6: write the template to ~/.zshrc, moving a
// different existing file to a Backup first. ~/.zshrc.local is never touched.
func (z Zsh) managedConfig(t *tracker, hadZshrc bool) error {
	path := z.sys.Path(".zshrc")
	t.stage("checking ~/.zshrc")
	current, err := os.ReadFile(path)
	missing := errors.Is(err, os.ErrNotExist)
	switch {
	case err != nil && !missing:
		return err
	case !missing && string(current) == ManagedConfig:
		return nil
	}
	backup := !missing && hadZshrc
	msg := "write the Managed config to ~/.zshrc"
	if backup {
		msg = "back up ~/.zshrc and write the Managed config"
	}
	return t.do(msg, func() error {
		if backup {
			name, err := z.backup(path)
			if err != nil {
				return err
			}
			t.stage("Backup of your previous ~/.zshrc: ~/" + name)
		}
		return writeFileAtomic(path, ManagedConfig, 0o644)
	})
}

// backup moves path to path.bak.<YYYYmmdd-HHMMSS> without overwriting an
// existing Backup, and returns the Backup's file name.
func (z Zsh) backup(path string) (string, error) {
	now := time.Now
	if z.now != nil {
		now = z.now
	}
	base := path + ".bak." + now().Format("20060102-150405")
	dst := base
	for i := 1; exists(dst); i++ {
		dst = fmt.Sprintf("%s-%d", base, i)
	}
	return filepath.Base(dst), os.Rename(path, dst)
}

// defaultShell is stage 7: make zsh the Default shell. A failure is only a
// Warning with the manual command.
func (z Zsh) defaultShell(ctx context.Context, t *tracker, chsh bool) {
	switch {
	case !chsh:
		return
	case z.sys.Facts.Container:
		t.stage("inside a container: leaving the Default shell as it is")
		return
	}
	t.stage("checking the Default shell")
	if out, err := z.sys.Run(ctx, "getent", "passwd", z.sys.Facts.User); err == nil {
		fields := strings.Split(strings.TrimSpace(out.Stdout), ":")
		if len(fields) >= 7 && filepath.Base(fields[6]) == "zsh" {
			return
		}
	}
	zsh := "/usr/bin/zsh"
	if out, err := z.sys.Run(ctx, "sh", "-c", "command -v zsh"); err == nil && strings.TrimSpace(out.Stdout) != "" {
		zsh = strings.TrimSpace(out.Stdout)
	}
	t.attempt("make zsh the Default shell", "couldn't change the Default shell; run: chsh -s "+zsh, func() error {
		_, err := z.sys.RunRoot(ctx, "chsh", "-s", zsh, z.sys.Facts.User)
		return err
	})
}

// writeFileAtomic writes content to path atomically (see writeAtomic).
func writeFileAtomic(path, content string, mode os.FileMode) error {
	return writeAtomic(path, strings.NewReader(content), mode)
}

// writeAtomic copies r to a temp file next to path, then renames it into
// place, so path is never left half-written.
func writeAtomic(path string, r io.Reader, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".jboot-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), mode); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

# jboot

Turn a fresh Debian or Ubuntu machine (WSL included) into a ready-to-work dev environment with one command.

```bash
curl -fsSL https://raw.githubusercontent.com/jnariai/jboot/main/install.sh | sh
```

Tick what you want, answer a couple of questions, and you're done. jboot asks for your sudo password once, shows progress, and ends with a summary of what changed and anything left for you to do.

> **No release has been published yet**, so the one-liner above doesn't work yet. Until the first release, run it from a clone with [`scripts/dev.sh`](#development).

## What it can set up

The checklist lists the Steps under three headings. Ticking a Step marks what it needs right away (e.g. ticking `lazysail` shows Docker Engine as "required by lazysail").

| Group | Step | What you get |
|---|---|---|
| Shell | `zsh` | zsh as your login shell, Oh My Zsh, autosuggestions, syntax highlighting, completions, history substring search and the [Starship](https://starship.rs) prompt |
| Git & GitHub | `git` | The latest stable git, from the [git-core PPA](https://launchpad.net/~git-core/+archive/ubuntu/ppa) on Ubuntu (Debian keeps its own git) |
| | `ssh` | An ed25519 SSH key, your git name and email, and the public key copied to your clipboard (on WSL), ready to paste into GitHub |
| | `lazygit` | [lazygit](https://github.com/jesseduffield/lazygit), latest release |
| Docker | `docker` | Docker Engine from Docker's official repository, usable **without sudo right away**, even in the terminal you ran jboot from |
| | `lazydocker` | [lazydocker](https://github.com/jesseduffield/lazydocker), latest release (adds `docker`) |
| | `lazysail` | [lazysail](https://github.com/jnariai/lazysail), latest release: a terminal UI for Laravel Sail projects, served at `https://<app>.test` in your Windows browser (WSL2; adds `docker`) |

`git`, `curl` and `ca-certificates` are always installed first.

### Good to know

- **It's safe to run again.** Each Step checks the machine first and only changes what's missing or out of date. Things that are already set up show as "already done". Running jboot again is also how you update lazygit, lazydocker, lazysail, Starship and the zsh plugins.
- **zsh: your `~/.zshrc` is managed.** jboot writes its own `~/.zshrc`. If you already had one that differs, it's moved to `~/.zshrc.bak.<date>` first. Put your own aliases and settings in `~/.zshrc.local`, which jboot never touches.
- **zsh: fonts.** The prompt uses icons that need a [Nerd Font](https://www.nerdfonts.com/) in your terminal app (on WSL, that's Windows Terminal). If you don't want one, answer "no" to the font question or pass `--zsh-no-nerd-font`.
- **Docker on WSL** needs systemd. If it's off, jboot turns it on in `/etc/wsl.conf` and asks you to run `wsl --shutdown` in Windows, then run jboot again.
- **Docker without sudo.** jboot adds you to the `docker` group. Because a new group only applies to new sessions, it also gives your current session access to the Docker socket, so `docker ps` works straight away.
- **Your SSH key** has no passphrase. An existing `~/.ssh/id_ed25519` is kept as it is.
- **lazysail** is only installed by jboot. Its HTTPS proxy and certificate are set up by lazysail itself: after the first install, run `lazysail proxy up` and `lazysail trust` once (the Summary reminds you). Running jboot again updates it; `lazysail update` does the same and also refreshes a running proxy.

## Usage

```bash
… | sh                                    # interactive checklist
… | sh -s -- install zsh lazygit --yes    # specific Steps, no questions
… | sh -s -- --all --yes                  # everything, no questions
… | sh -s -- --dry-run                    # show what would change; changes nothing, no sudo
… | sh -s -- --keep                       # also keep jboot in ~/.local/bin
```

Here `…` is `curl -fsSL https://raw.githubusercontent.com/jnariai/jboot/main/install.sh`. By default the downloaded binary is checked against the release checksums, run, then deleted. With `--keep`, `jboot` stays in `~/.local/bin`, and you can run the commands below directly:

```
jboot                      interactive checklist
jboot install <step>...    run the given Steps (and what they need)
jboot list                 list the Steps
jboot version

--all                      select every Step
-y, --yes                  ask nothing; use defaults and flags
--dry-run                  show what would happen, change nothing, no sudo
--no-color                 no colours (NO_COLOR works too)
--ssh-email <email>        email for git and your SSH key
--ssh-name <name>          name for git commits
--zsh-no-chsh              don't make zsh your login shell
--zsh-no-nerd-font         plain-text prompt symbols, no Nerd Font needed
```

With `--yes`, the `ssh` Step needs `--ssh-email` and `--ssh-name`, unless git already has your name and email.

### When something goes wrong

The summary marks each Step ✔ done, ↺ already done, ✘ failed or ↷ skipped (a Step is skipped when one it needs failed). The full output of every command is in `~/.cache/jboot/run-<date>.log`, and failed Steps point to it. Fix the cause and run jboot again: it picks up where it left off.

Exit codes: `0` when nothing failed, `1` when a Step failed or the system isn't supported, `2` for bad usage, `130` when cancelled.

## Supported systems

Debian 12+ and Ubuntu 22.04+, including WSL, on amd64 and arm64. Run it as your normal user, not with `sudo`. jboot asks for sudo itself. Other apt-based distros may work but aren't tested, and the `docker` Step supports only Debian and Ubuntu.

## Development

Needs Go (see `go.mod`).

```bash
go test ./...                   # unit tests
scripts/dev.sh --dry-run        # the real one-liner flow with your local build; changes nothing
scripts/dev.sh                  # the real thing: sets up this machine
scripts/dev.sh --keep --all -y  # any install.sh / jboot arguments work
```

`scripts/dev.sh` builds jboot and runs it through `install.sh`, including the download, checksum check and cleanup. If Go isn't on your `PATH`, set `GO=/path/to/go`. Without `--dry-run` it really changes the machine, so prefer a throwaway WSL distro: `wsl --install -d Ubuntu --name jboot-test`, and afterwards `wsl --unregister jboot-test`.

- Each Step is one file in [`internal/steps/`](internal/steps/), registered in [`registry.go`](internal/steps/registry.go). A Step checks the machine, makes only the changes that are needed (through the tracker, which handles `--dry-run`), and reports Done, Already Done or Failed.
- CI runs lint and unit tests, then end-to-end runs in `ubuntu:22.04`, `ubuntu:24.04` and `debian:12` containers ([`e2e/`](e2e/)). Pushing a `v*` tag releases with GoReleaser.
- [CONTEXT.md](CONTEXT.md) defines the project's vocabulary (Step, Run, Follow-up…). [docs/adr/](docs/adr/) records the main decisions.

## License

MIT

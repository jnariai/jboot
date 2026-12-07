# Go binary, run once via a curl one-liner

jboot is written in Go for its interactive terminal UI (Charm's Bubble Tea, huh and lipgloss), which plain shell can't match. A fresh machine has no Go toolchain, so users never build it. A short `install.sh`, fetched with `curl -fsSL … | sh`, downloads the prebuilt release binary for the machine's CPU type (amd64/arm64), runs it attached to `/dev/tty`, and deletes it afterwards. `--keep` installs it to `~/.local/bin` instead.

## Considered Options

- **Pure shell script**: no build or release pipeline, but the interface is limited to colours or an extra dependency such as `gum`.
- **`go install`**: requires Go on a fresh machine, which defeats the purpose.

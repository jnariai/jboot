#!/bin/sh
# Run the One-liner flow against this checkout instead of a GitHub release.
#
#   scripts/dev.sh                      # same as: curl … | sh
#   scripts/dev.sh --dry-run            # same as: curl … | sh -s -- --dry-run
#   scripts/dev.sh --keep --all --yes   # any install.sh / jboot arguments
#
# It builds jboot from the working tree, packages it exactly like a release
# (jboot_linux_<arch>.tar.gz + checksums.txt), then pipes the real install.sh
# into sh with JBOOT_BASE_URL=file://… so download, checksum check, /dev/tty
# handoff and clean-up all run unchanged.
#
# This really sets up the machine it runs on. Use --dry-run, or a throwaway
# WSL distro, unless you mean it.
#
# Needs Go; set GO=/path/to/go if it isn't on PATH.

set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
go=${GO:-go}

command -v "$go" >/dev/null 2>&1 || {
	echo "dev.sh: Go not found; install it or set GO=/path/to/go" >&2
	exit 1
}

case "$(uname -m)" in
x86_64 | amd64) arch="amd64" ;;
aarch64 | arm64) arch="arm64" ;;
*)
	echo "dev.sh: unsupported CPU type: $(uname -m)" >&2
	exit 1
	;;
esac

dist=$(mktemp -d)
trap 'rm -rf "$dist"' EXIT
trap 'exit 130' INT TERM

version="dev"
if git -C "$root" rev-parse --short HEAD >/dev/null 2>&1; then
	version="dev-$(git -C "$root" rev-parse --short HEAD)"
fi

printf 'Building jboot %s from %s...\n' "$version" "$root"
(cd "$root" && CGO_ENABLED=0 "$go" build -trimpath \
	-ldflags "-s -w -X main.version=$version" \
	-o "$dist/jboot" ./cmd/jboot)

# Package like GoReleaser (see .goreleaser.yaml): binary at the archive root.
asset="jboot_linux_${arch}.tar.gz"
tar -czf "$dist/$asset" -C "$dist" jboot
rm "$dist/jboot"
(cd "$dist" && sha256sum "$asset" >checksums.txt)

# Feed install.sh on stdin, like `curl … | sh -s -- "$@"`.
status=0
JBOOT_BASE_URL="file://$dist" sh -s -- "$@" <"$root/install.sh" || status=$?
exit "$status"

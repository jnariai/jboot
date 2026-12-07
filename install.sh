#!/bin/sh
# jboot one-liner bootstrap.
#
#   curl -fsSL https://raw.githubusercontent.com/jnariai/jboot/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/jnariai/jboot/main/install.sh | sh -s -- --keep --all --yes
#
# Downloads the release binary for this machine, verifies its checksum, runs
# it, and deletes it (unless --keep). Everything is inside main() so a
# partially downloaded script runs nothing.

main() {
	set -eu

	repo="jnariai/jboot"

	err() {
		printf 'jboot: %s\n' "$*" >&2
		exit 1
	}

	[ "$(uname -s)" = "Linux" ] || err "only Linux is supported"

	case "$(uname -m)" in
	x86_64 | amd64) arch="amd64" ;;
	aarch64 | arm64) arch="arm64" ;;
	*) err "unsupported CPU type: $(uname -m)" ;;
	esac

	for cmd in curl tar sha256sum; do
		command -v "$cmd" >/dev/null 2>&1 ||
			err "$cmd is required: sudo apt-get update && sudo apt-get install -y curl tar coreutils"
	done

	# Pull --keep out of the arguments; pass the rest to jboot.
	keep=0
	n=$#
	while [ "$n" -gt 0 ]; do
		a=$1
		shift
		if [ "$a" = "--keep" ]; then keep=1; else set -- "$@" "$a"; fi
		n=$((n - 1))
	done

	# JBOOT_BASE_URL (development only, set by scripts/dev.sh) points at a
	# folder laid out like a release, e.g. file:///tmp/xyz.
	if [ -n "${JBOOT_BASE_URL:-}" ]; then
		base="${JBOOT_BASE_URL%/}"
	elif [ -n "${JBOOT_VERSION:-}" ]; then
		base="https://github.com/$repo/releases/download/$JBOOT_VERSION"
	else
		base="https://github.com/$repo/releases/latest/download"
	fi
	asset="jboot_linux_${arch}.tar.gz"

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 130' INT TERM

	printf 'Downloading jboot (%s)...\n' "$arch"
	curl -fsSL -o "$tmp/$asset" "$base/$asset" || err "download failed: $base/$asset"
	curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || err "download failed: $base/checksums.txt"

	(cd "$tmp" && grep " ${asset}\$" checksums.txt | sha256sum -c --status) ||
		err "checksum mismatch for $asset; refusing to run it"

	tar -xzf "$tmp/$asset" -C "$tmp" jboot
	bin="$tmp/jboot"

	if [ "$keep" -eq 1 ]; then
		mkdir -p "$HOME/.local/bin"
		install -m 0755 "$bin" "$HOME/.local/bin/jboot"
		bin="$HOME/.local/bin/jboot"
		printf 'Installed %s\n' "$bin"
	fi

	# When piped into sh, stdin is the script itself; give jboot the terminal.
	# The probe runs in a subshell: in dash a failed redirect on a builtin
	# exits the whole shell (status 2) when there is no terminal (e.g. CI).
	status=0
	if [ -r /dev/tty ] && (: </dev/tty) 2>/dev/null; then
		"$bin" "$@" </dev/tty || status=$?
	else
		"$bin" "$@" || status=$?
	fi
	exit "$status"
}

main "$@"

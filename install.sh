#!/bin/sh
# Builds gh-waitor and installs it as a command.
#   ./install.sh               install to $PREFIX/bin (default: ~/.local/bin)
#   PREFIX=/usr/local ./install.sh
#   ./install.sh --uninstall   remove it again
set -eu

cd "$(dirname "$0")"
bindir="${PREFIX:-$HOME/.local}/bin"
target="$bindir/gh-waitor"

if [ "${1:-}" = "--uninstall" ]; then
	rm -f "$target"
	echo "removed $target"
	exit 0
fi
if [ $# -gt 0 ]; then
	echo "usage: ./install.sh [--uninstall]" >&2
	exit 2
fi

command -v go >/dev/null 2>&1 || { echo "install.sh: Go is required (https://go.dev/dl/)" >&2; exit 1; }

mkdir -p "$bindir"
# Build next to the target and rename, so a running gh-waitor is never
# overwritten in place.
go build -trimpath -ldflags "-s -w" -o "$target.new" .
mv -f "$target.new" "$target"
echo "installed $("$target" --version) to $target"

case ":$PATH:" in
*":$bindir:"*) ;;
*)
	echo
	echo "$bindir is not on your PATH. Add this line to your shell profile (~/.zshrc, ~/.bashrc):"
	echo "  export PATH=\"$bindir:\$PATH\""
	;;
esac

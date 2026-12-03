#!/bin/sh
set -eu

usage() {
	cat <<'USAGE'
Install Ship Stack on Linux or macOS.

Usage: sh install.sh [--version vX.Y.Z] [--bin-dir DIRECTORY]

The default destination is $HOME/.local/bin.
USAGE
}

fail() {
	printf 'Ship Stack installer: %s\n' "$*" >&2
	exit 1
}

version=latest
destination=${HOME:?HOME is required}/.local/bin
while [ "$#" -gt 0 ]; do
	case "$1" in
		--version)
			[ "$#" -gt 1 ] || fail "--version needs a value"
			version=$2
			shift 2 ;;
		--bin-dir)
			[ "$#" -gt 1 ] && [ -n "$2" ] || fail "--bin-dir needs a directory"
			destination=$2
			shift 2 ;;
		--help|-h) usage; exit 0 ;;
		*) fail "unknown option $1" ;;
	esac
done

case "$version" in
	latest) ;;
	v[0-9]*)
		case "$version" in *[!a-zA-Z0-9.-]*) fail "invalid release tag $version" ;; esac ;;
	*) fail "use a release tag such as v0.1.0 or latest" ;;
esac

case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) fail "download the archive for your system from the release page" ;;
esac

case "$(uname -m)" in
	x86_64|amd64) arch=amd64 ;;
	aarch64|arm64) arch=arm64 ;;
	*) fail "supported architectures are amd64 and arm64" ;;
esac

base=${SHIP_STACK_RELEASE_ROOT:-https://github.com/ship-ecosystem/ship-stack/releases}
if [ "$version" = latest ]; then
	source_url=$base/latest/download
else
	source_url=$base/download/$version
fi
archive=ship-stack_${os}_${arch}.tar.gz
temporary=$(mktemp -d)
staged=
cleanup() {
	rm -rf "$temporary"
	if [ -n "$staged" ]; then
		rm -f "$staged"
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

download() {
	curl --fail --silent --show-error --location "$source_url/$1" -o "$temporary/$1"
}
download SHA256SUMS
download "$archive"
expected=$(awk -v archive="$archive" '$2 == archive { print $1 }' "$temporary/SHA256SUMS")
[ "${#expected}" -eq 64 ] || fail "release manifest has no valid checksum for $archive"
case "$expected" in *[!a-f0-9]*) fail "release manifest has an invalid checksum" ;; esac
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$temporary/$archive")
elif command -v shasum >/dev/null 2>&1; then
	actual=$(shasum -a 256 "$temporary/$archive")
else
	fail "sha256sum or shasum is required to verify the download"
fi
[ "${actual%% *}" = "$expected" ] || fail "archive checksum mismatch"
tar -xzf "$temporary/$archive" -C "$temporary" ship-stack
mkdir -p "$destination"
[ ! -d "$destination/ship-stack" ] || fail "$destination/ship-stack is a directory"
staged=$(mktemp "$destination/.ship-stack.XXXXXXXX")
cat "$temporary/ship-stack" > "$staged"
chmod 755 "$staged"
mv -f "$staged" "$destination/ship-stack"
staged=
printf 'Installed %s\n' "$destination/ship-stack"
case ":$PATH:" in
	*":$destination:"*) ;;
	*) printf 'Add %s to PATH or run the executable by its full path.\n' "$destination" ;;
esac

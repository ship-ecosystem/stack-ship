#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd -P)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) printf '%s\n' 'This installer test requires Linux or macOS.' >&2; exit 1 ;;
esac
archive=ship-stack_${os}_$(go env GOARCH).tar.gz
release_root=$scratch/releases
assets=$release_root/latest/download
mkdir -p "$assets" "$scratch/build" "$scratch/client workspace"
cd "$root"
go build -ldflags '-X main.version=v0.0.1' -o "$scratch/build/ship" ./cmd/ship-stack
tar -czf "$assets/$archive" -C "$scratch/build" ship
(
	cd "$assets"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$archive"
	else
		shasum -a 256 "$archive"
	fi
) > "$assets/SHA256SUMS"

cd "$scratch/client workspace"
export SHIP_STACK_RELEASE_ROOT=file://$release_root
project="client's stack"
sh "$root/install.sh" -o "$project"
test "$("$project/ship" --version)" = 'ship-stack v0.0.1'
test ! -e "$project/ship.json"
"$project/ship" init --no-interaction --service redis
test -f "$project/docker-compose.generated.yml"
test -f "$project/docker/ship/schema/ship.schema.json"
test ! -e "$project/docker/ship-stack"
test -f "$project/.env"
test ! -e ship.json
sh "$root/install.sh" -o "$project"

mkdir existing
printf '%s\n' 'User file' > existing/ship
if sh "$root/install.sh" -o existing > "$scratch/error.log" 2>&1; then exit 1; fi
grep -q 'belongs to another installation' "$scratch/error.log"
grep -qx 'User file' existing/ship

printf '%s' 'Corrupt archive' >> "$assets/$archive"
if sh "$root/install.sh" -o corrupt > "$scratch/error.log" 2>&1; then exit 1; fi
grep -q 'archive checksum mismatch' "$scratch/error.log"
test ! -e corrupt

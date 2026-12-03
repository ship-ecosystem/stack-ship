#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
version=${1:?Usage: scripts/build-release.sh vX.Y.Z [OUT_DIR]}
out=${2:-"$root/dist"}
case "$version" in
	v[0-9]*)
		case "$version" in *[!a-zA-Z0-9.-]*) echo "Invalid release tag" >&2; exit 1 ;; esac ;;
	*) echo "Invalid release tag" >&2; exit 1 ;;
esac
mkdir -p "$out"
out=$(CDPATH= cd -- "$out" && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
cd "$root"

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
	os=${target%/*}
	arch=${target#*/}
	name=ship
	if [ "$os" = windows ]; then
		name=ship.exe
	fi
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags="-s -w -X main.version=$version" -o "$temporary/$name" ./cmd/ship-stack
	tar -czf "$out/ship-stack_${os}_${arch}.tar.gz" -C "$temporary" "$name"
	rm "$temporary/$name"
done

cp "$root/install.sh" "$out/install.sh"
cp "$root/install.ps1" "$out/install.ps1"
(
	cd "$out"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum ship-stack_*.tar.gz install.sh install.ps1 > SHA256SUMS
	else
		shasum -a 256 ship-stack_*.tar.gz install.sh install.ps1 > SHA256SUMS
	fi
)

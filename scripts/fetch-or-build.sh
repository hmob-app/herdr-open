#!/bin/sh
# Install bin/herdr-open for this plugin: download the release asset matching the
# manifest version and check it against the release's SHA256SUMS; on any miss (no
# release, unknown platform, network error, checksum mismatch) build from source with Go.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
repo=${HERDR_OPEN_REPO:-hmob-app/herdr-open}
version=$(sed -n 's/^version *= *"\([^"]*\)".*/\1/p' "$root/herdr-plugin.toml" | head -n 1)
mkdir -p "$root/bin"
out="$root/bin/herdr-open"

build() {
  echo "herdr-open: $1; building from source" >&2
  [ -d /usr/local/go/bin ] && PATH="$PATH:/usr/local/go/bin"
  if ! command -v go >/dev/null 2>&1; then
    echo "herdr-open: Go is not installed (https://go.dev/dl/); cannot build" >&2
    exit 1
  fi
  cd "$root"
  exec go build -trimpath -ldflags "-s -w -X main.version=$version-src" -o "$out" .
}

fetch() { # url dest
  if command -v curl >/dev/null 2>&1; then curl -fsSL --retry 2 -o "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then wget -q -O "$2" "$1"
  else return 1; fi
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
  else shasum -a 256 "$1" | awk '{print $1}'; fi
}

case "$(uname -s)/$(uname -m)" in
  Linux/x86_64|Linux/amd64) asset=herdr-open-linux-amd64 ;;
  Linux/aarch64|Linux/arm64) asset=herdr-open-linux-arm64 ;;
  Darwin/arm64) asset=herdr-open-darwin-arm64 ;;
  Darwin/x86_64) asset=herdr-open-darwin-amd64 ;;
  *) build "no release binary for $(uname -s)/$(uname -m)" ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
base="https://github.com/$repo/releases/download/v$version"
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || build "release v$version is not available"
fetch "$base/$asset" "$tmp/$asset" || build "could not download $asset"
expected=$(awk -v a="$asset" '$2 == a || $2 == "*"a {print $1}' "$tmp/SHA256SUMS")
[ -n "$expected" ] || build "SHA256SUMS does not list $asset"
[ "$(sha256 "$tmp/$asset")" = "$expected" ] || build "checksum mismatch for $asset"
chmod 755 "$tmp/$asset"
mv "$tmp/$asset" "$out"
echo "herdr-open: installed $asset v$version (checksum verified)" >&2

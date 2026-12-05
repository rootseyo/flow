#!/bin/sh
set -eu

destination=${1:-bin/agent-downloads}
version=${2:-0.1.0-dev}
mkdir -p "$destination"
staging=$(mktemp -d "$destination/.build.XXXXXXXX")
trap 'rm -rf "$staging"' EXIT HUP INT TERM

for platform in windows linux darwin; do
    for arch in amd64 arm64; do
        name="brightflow-agent-$platform-$arch"
        if [ "$platform" = windows ]; then name="$name.exe"; fi
        CGO_ENABLED=0 GOOS="$platform" GOARCH="$arch" go build -mod=readonly -buildvcs=false -trimpath \
            -ldflags="-s -w -X main.version=$version" -o "$staging/$name" ./cmd/brightflow-agent
    done
done
(
    cd "$staging"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum brightflow-agent-* > SHA256SUMS
    else
        shasum -a 256 brightflow-agent-* > SHA256SUMS
    fi
)
mv "$staging"/brightflow-agent-* "$staging"/SHA256SUMS "$destination/"

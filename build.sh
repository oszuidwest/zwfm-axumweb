#!/usr/bin/env bash
# Builds the program for all supported systems in dist/.
set -euo pipefail
cd "$(dirname "$0")"
export CGO_ENABLED=0
mkdir -p dist
build() { # system, architecture, file name
  GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "-s -w" -o "dist/$3" .
}
build windows amd64 axumweb-windows-amd64.exe
build linux amd64 axumweb-linux-amd64
build linux arm64 axumweb-linux-arm64
build darwin arm64 axumweb-macos-arm64

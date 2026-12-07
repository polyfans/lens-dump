#!/usr/bin/env bash
# Build lens-dump for Windows, Linux and macOS into dist/. Needs only Go (cross-compiles, no cgo).
set -euo pipefail
cd "$(dirname "$0")"
GO=${GO:-go}
VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
command -v "$GO" >/dev/null || GO=~/.local/go/bin/go
mkdir -p dist
for target in windows/amd64 linux/amd64 darwin/arm64; do
  os=${target%/*} arch=${target#*/}
  out=dist/lens-dump-$os-$arch
  [ "$os" = windows ] && out=$out.exe
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch "$GO" build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$out" .
  echo "built $out ($VERSION)"
done

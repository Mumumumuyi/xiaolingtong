#!/usr/bin/env bash
# Builds dist/xlt.exe (command line and service) and dist/小灵通.exe (double-clickable window).
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/c/Program Files/Go/bin"
V="$(cat VERSION)"
mkdir -p dist
go build -trimpath -ldflags "-s -w -X xiaolingtong/internal/daemon.Version=$V" -o dist/xlt.exe ./cmd/xlt
go build -trimpath -ldflags "-s -w -H windowsgui -X main.gui=1 -X xiaolingtong/internal/daemon.Version=$V" -o "dist/小灵通.exe" ./cmd/xlt
cp README.md LICENSE dist/
cp scripts/AGENTS.dist.md dist/AGENTS.md
cp -r third_party dist/
rm -f dist/*.exe~ 2>/dev/null || true # left over when the old program is still running
ls -l dist

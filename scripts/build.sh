#!/usr/bin/env bash
set -euo pipefail

APP_NAME="DuplicateChecker"
OUT_DIR="dist"
mkdir -p "$OUT_DIR"

echo "Building $APP_NAME for macOS (arm64/amd64), Windows (amd64), and Linux (amd64/arm64)..."

build_one() {
  local goos=$1
  local goarch=$2
  local ext=$3
  local out="$OUT_DIR/${APP_NAME}-${goos}-${goarch}${ext}"
  echo "  -> $out"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath -ldflags="-s -w" -o "$out" .
}

build_one darwin arm64 ""
build_one darwin amd64 ""
build_one windows amd64 ".exe"
build_one linux amd64 ""
build_one linux arm64 ""

echo "Done! Binaries written to $OUT_DIR/"

#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

BIN="./DuplicateChecker"
if [ ! -f "$BIN" ]; then
  echo "未找到 $BIN，请先编译或下载 Linux 版本放于本目录。"
  exit 1
fi

chmod +x "$BIN"
exec "$BIN" "$@"

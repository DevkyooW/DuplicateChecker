#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

BIN="./DuplicateChecker"
if [ ! -f "$BIN" ]; then
  echo "未找到 $BIN，请先构建或将对应 macOS 版本的可执行文件放于此目录。"
  exit 1
fi

# 自动移除 macOS 隔离属性，避免首次双击触发 Gatekeeper 拦截
xattr -dr com.apple.quarantine "$BIN" 2>/dev/null || true
chmod +x "$BIN"

exec "$BIN" "$@"

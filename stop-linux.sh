#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

if [ -x "./DuplicateChecker" ]; then
  ./DuplicateChecker -stop
else
  echo "未找到 DuplicateChecker 可执行文件。"
fi

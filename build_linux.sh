#!/usr/bin/env bash
# 构建 Linux 版 ToolDatasetStudio（单二进制，前端已嵌入）。
# 用法：./build_linux.sh          # 构建前端 + 后端
#       SKIP_WEB=1 ./build_linux.sh   # 只编译后端（web/dist 已构建过时）
set -euo pipefail
cd "$(dirname "$0")"

if [ "${SKIP_WEB:-0}" != "1" ]; then
  if command -v npm >/dev/null 2>&1; then
    echo "==> 构建前端 (web/dist)"
    (cd web && npm install && npm run build)
  else
    echo "警告：未找到 npm，跳过前端构建，使用现有 web/dist。" >&2
    echo "      如页面是占位页，请先安装 Node 20+ 后重新运行。" >&2
  fi
fi

echo "==> 编译后端 (Linux amd64)"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o tool-dataset-studio ./cmd/server
echo "完成：./tool-dataset-studio"
echo "运行：./tool-dataset-studio 然后浏览器打开 http://127.0.0.1:8080"

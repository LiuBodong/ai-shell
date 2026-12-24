#!/usr/bin/env bash
set -euo pipefail

ROOT=$(cd "$(dirname "$0")" && pwd)
DEST=${1:-"$ROOT/bin/aishell"}

if ! command -v go >/dev/null 2>&1; then
  echo "找不到 go 命令，请先安装 Go。" >&2
  exit 1
fi

mkdir -p "$(dirname "$DEST")"
(cd "$ROOT" && CGO_ENABLED=0 go build -o "$DEST" ./cmd/aishell)

echo "已编译: $DEST"
echo
echo "接下来："
echo "  1. 把密钥放进环境变量，例如在 ~/.zshrc 里加：export DEEPSEEK_API_KEY=sk-..."
echo "  2. 在 ~/.zshrc 里加一行：source $ROOT/aishell.plugin.zsh"
echo "  3. 重新打开终端，输入自然语言后按 Ctrl+X Ctrl+A"
echo
echo "如果用 Oh My Zsh，把仓库放到 \${ZSH_CUSTOM:-~/.oh-my-zsh/custom}/plugins/aishell，"
echo "并在 ~/.zshrc 的 plugins=(...) 里加上 aishell 即可。"

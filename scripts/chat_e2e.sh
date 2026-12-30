#!/usr/bin/env bash
# 聊天室协议 e2e：启动真实 gateway（进程内），用 Agent API Key 走通协议并验证双客户端长轮询。
# 用法：./scripts/chat_e2e.sh
set -euo pipefail

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$PROJECT_DIR"
exec go test -tags e2e ./gateway -run TestChatE2E -v "$@"

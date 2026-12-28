#!/usr/bin/env bash
# 本地 gateway 测试启动脚本：构建临时二进制，用独立 workdir 和端口跑 gateway
# 用法：
#   ./gwtest.sh [--port N] [--workdir DIR] [--name NAME]   启动（前台）
#   ./gwtest.sh stop                                        停止
set -euo pipefail

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN="$PROJECT_DIR/bty"
WORKDIR=/tmp/bty-gwtest
PORT=18769
NAME=testgw

while [[ $# -gt 0 ]]; do
  case "$1" in
    stop)
      if [[ -f "$WORKDIR/gateway_info" ]]; then
        PID=$(python3 -c "import json;print(json.load(open('$WORKDIR/gateway_info'))['pid'])")
        kill "$PID" 2>/dev/null && echo "已停止 gateway (pid=$PID)" || echo "进程 $PID 不在运行"
      else
        echo "未找到 $WORKDIR/gateway_info，可能未启动过"
      fi
      exit 0
      ;;
    --port) PORT="$2"; shift 2 ;;
    --workdir) WORKDIR="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    *) echo "未知参数: $1"; exit 1 ;;
  esac
done

echo "构建中..."
(cd "$PROJECT_DIR" && make build)


mkdir -p "$WORKDIR"
ARGS=(--port "$PORT" --workdir "$WORKDIR" gateway "$NAME")

# root 运行时需降权到非 root 用户（gateway root 分支会 fork 降权）
if [[ $(id -u) -eq 0 ]]; then
  RUN_USER="${SUDO_USER:-$(logname 2>/dev/null || true)}"
  if [[ -z "$RUN_USER" ]]; then
    echo "ERROR: root 运行但无法确定目标用户，请用 sudo -u <user> $0 运行"; exit 1
  fi
  chown -R "$RUN_USER" "$WORKDIR"
  ARGS=(--user "$RUN_USER" "${ARGS[@]}")
fi

echo "访问地址: http://127.0.0.1:$PORT/"
echo "workdir : $WORKDIR （日志在 $WORKDIR/logs/）"
echo "OTP 账户: $NAME （首次启动会生成 OTP 密钥，看启动输出中的 otpauth:// 链接）"
echo "停止    : $0 stop"
exec "$BIN" "${ARGS[@]}"

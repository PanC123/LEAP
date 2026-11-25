#!/bin/sh
# 部署 bench 二进制到压测节点
#
# 用法：
#   ./scripts/deploy.sh <host> [local-binary]
#
# 环境：
#   BENCH_SSH_KEY  SSH 私钥路径（默认 /tmp/bench_key）
#   BENCH_SSH_USER SSH 用户（默认 root）
#
# 说明：
#   - 只替换二进制，不动远端已有进程（重启需另行处理）
#   - 远端目录默认 /opt/bench，数据目录 /var/lib/bench
#   - 幂等：重复执行会覆盖二进制
#   - 部署后校验 md5，确保远端确实是新版本

set -eu

HOST="${1:?用法: $0 <host> [local-binary]}"
BIN="${2:-dist/bench-linux-amd64}"
SSH_USER="${BENCH_SSH_USER:-root}"
SSH_KEY="${BENCH_SSH_KEY:-/tmp/bench_key}"
REMOTE_DIR="${BENCH_REMOTE_DIR:-/opt/bench}"
DATA_DIR="${BENCH_DATA_DIR:-/var/lib/bench}"

[ -f "$BIN" ] || { echo "找不到二进制: $BIN" >&2; exit 1; }
[ -f "$SSH_KEY" ] || { echo "找不到私钥: $SSH_KEY" >&2; exit 1; }

LOCAL_MD5=$(md5 -q "$BIN" 2>/dev/null || md5sum "$BIN" | cut -d' ' -f1)
echo "==> 部署 $BIN 到 $SSH_USER@$HOST:${REMOTE_DIR} (md5 ${LOCAL_MD5})"

# 先确保远端目录存在，再传；传完原子替换，避免中途留下半个文件
ssh -i "$SSH_KEY" -o StrictHostKeyChecking=no "$SSH_USER@$HOST" "mkdir -p '$REMOTE_DIR' '$DATA_DIR'"
scp -i "$SSH_KEY" -o StrictHostKeyChecking=no "$BIN" "$SSH_USER@$HOST:$REMOTE_DIR/bench.new"
ssh -i "$SSH_KEY" -o StrictHostKeyChecking=no "$SSH_USER@$HOST" \
  "chmod +x '$REMOTE_DIR/bench.new' && mv -f '$REMOTE_DIR/bench.new' '$REMOTE_DIR/bench' && mkdir -p '$DATA_DIR'"

# 校验：远端 md5 必须与本地一致
REMOTE_MD5=$(ssh -i "$SSH_KEY" -o StrictHostKeyChecking=no "$SSH_USER@$HOST" "md5sum '$REMOTE_DIR/bench' | cut -d' ' -f1")
if [ "$REMOTE_MD5" != "$LOCAL_MD5" ]; then
  echo "部署校验失败：本地 $LOCAL_MD5 != 远端 $REMOTE_MD5" >&2
  exit 1
fi

ssh -i "$SSH_KEY" -o StrictHostKeyChecking=no "$SSH_USER@$HOST" \
  "'$REMOTE_DIR/bench' --version && echo '  远端目录: $REMOTE_DIR' && echo '  数据目录: $DATA_DIR' && echo '  md5 校验: 通过'"

#!/bin/sh
# 端到端联调检查：验证 bench 工具与真实 Artifactory 的联通与行为
#
# 用法：
#   ./scripts/e2e-check.sh
#
# 环境变量：
#   AF_URL      Artifactory 根地址（必填，例如 http://artifactory.example.com/artifactory）
#   AF_REPO    压测仓库（默认 bench-local）
#   AF_USER    用户名（默认 admin）
#   AF_PASS     密码（必填，通过环境变量提供；不要写进仓库）

set -eu

AF_URL="${AF_URL:?请通过 AF_URL 提供 Artifactory 根地址}"
AF_REPO="${AF_REPO:-bench-local}"
AF_USER="${AF_USER:-admin}"
AF_PASS="${AF_PASS:?请通过 AF_PASS 提供 Artifactory 密码}"
AUTH="$AF_USER:$AF_PASS"

PASS=0
FAIL=0

ok()   { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad()  { echo "  ✗ $1"; FAIL=$((FAIL+1)); }
check(){ if [ "$2" = "0" ]; then ok "$1"; else bad "$1"; fi; }

echo "==> Artifactory 连通性"
code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" "$AF_URL/api/system/version" --max-time 10)
[ "$code" = "200" ] && ok "版本接口 200" || bad "版本接口返回 $code"

code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" "$AF_URL/api/repositories/$AF_REPO" --max-time 10)
[ "$code" = "200" ] && ok "仓库 $AF_REPO 存在" || bad "仓库 $AF_REPO 返回 $code"

echo "==> 上传 / 去重 / 下载 行为"
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
dd if=/dev/urandom of="$T/f.bin" bs=1M count=8 2>/dev/null

code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" -X PUT --data-binary @"$T/f.bin" \
  "$AF_URL/$AF_REPO/e2e/f.bin" --max-time 60)
[ "$code" = "201" ] && ok "首次上传 201" || bad "首次上传返回 $code"

code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" -X PUT --data-binary @"$T/f.bin" \
  "$AF_URL/$AF_REPO/e2e/f.bin" --max-time 60)
[ "$code" = "201" ] && ok "重复上传 201（内容寻址去重，应命中且不落盘）" || bad "重复上传返回 $code"

code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" "$AF_URL/$AF_REPO/e2e/f.bin" --max-time 60)
[ "$code" = "200" ] && ok "下载 200" || bad "下载返回 $code"

code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" "$AF_URL/$AF_REPO/e2e/missing.bin" --max-time 30)
[ "$code" = "404" ] && ok "不存在的文件返回 404" || bad "缺失文件返回 $code"

echo "==> 清理"
code=$(curl -s -o /dev/null -w '%{http_code}' -u "$AUTH" -X DELETE "$AF_URL/$AF_REPO/e2e/f.bin" --max-time 30)
[ "$code" = "204" ] && ok "删除 204" || bad "删除返回 $code"

echo
echo "==> 结果: 通过 $PASS / 失败 $FAIL"
[ "$FAIL" = "0" ] || exit 1

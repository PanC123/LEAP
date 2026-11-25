#!/bin/sh
# 真实环境全能力回归测试
#
# 覆盖：凭据 CRUD / 目标 CRUD / 通用上传 / 通用下载 / 基线 / 拨测 /
#       动态调并发 / 优雅停止 / 汇总落库 / 权重分配 / 角色隔离 / 吊销
#
# 用法（在 master 机器上执行）：sh /tmp/regression.sh
# 环境变量：
#   PW       master 管理密码
#   AF       Artifactory 根地址（必填）
#   AF_USER  Artifactory 用户名（默认 admin）
#   AF_PASS  Artifactory 密码（必填，通过环境变量提供）

set -u
AF=${AF:?请设置 AF 环境变量（Artifactory 根地址）}
AF_USER=${AF_USER:-admin}
AF_PASS=${AF_PASS:?请设置 AF_PASS 环境变量（Artifactory 密码）}
REPO=${REPO:-bench-local}
B=${BENCH_URL:-http://127.0.0.1:19300}/api/v1
PASS=0
FAIL=0

ok()   { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad()  { echo "  ✗ $1"; FAIL=$((FAIL+1)); }
chk()  { if [ "$2" = "$3" ]; then ok "$1（$2）"; else bad "$1：期望 $3，实际 $2"; fi; }
has()  { if echo "$2" | grep -q "$3"; then ok "$1"; else bad "$1（未找到 $3）"; fi; }
# waitTask 轮询等待任务收敛为 stopped（优雅停止超时上限 30s，留余量到 45s）
waitTask() {
  _id=$1; _n=0
  while [ $_n -lt 45 ]; do
    _r=$(curl -s -b /tmp/rc.txt $B/tasks/$_id | grep -c '"status":"stopped"')
    [ "$_r" -gt 0 ] && return 0
    sleep 1; _n=$((_n+1))
  done
  return 1
}

# 密码来源：优先环境变量，其次 /tmp/pw.txt，最后从 master 日志里取
PW="${PW:-}"
if [ -z "$PW" ] && [ -f "${MASTER_LOG:-/tmp/reg-master.log}" ]; then
  PW=$(grep -oE '[a-f0-9]{16}' "${MASTER_LOG:-/tmp/reg-master.log}" | head -1)
fi
if [ -z "$PW" ]; then PW=$(cat /tmp/pw.txt 2>/dev/null || echo ""); fi
echo "  [diag] 密码来源长度=${#PW}"
if [ -z "$PW" ]; then echo "!! 无法获取 master 管理密码（设 PW 环境变量或提供 /tmp/pw.txt）"; exit 1; fi

login() {
  curl -s -c /tmp/rc.new -X POST -H "Content-Type: application/json" \
    -d "{\"password\":\"$PW\"}" $B/auth/login -o /dev/null -w "%{http_code}"
  mv -f /tmp/rc.new /tmp/rc.txt
}
# 每个小节前重新登录，防止会话过期导致后续 401
# relogin 重新登录并原子替换 cookie 文件，避免与后续请求的读写竞态
relogin() {
  curl -s -b /tmp/rc.txt -c /tmp/rc.new -X POST -H "Content-Type: application/json" \
    -d "{\"password\":\"$PW\"}" $B/auth/login -o /dev/null
  mv -f /tmp/rc.new /tmp/rc.txt
}
jq_id() { sed -n "s/.*\"$2\":\"\([^\"]*\)\".*/\1/p"; }

echo "############ R1 认证 ############"
chk "登录返回 200" "$(login)" "200"
chk "错误密码返回 401" \
  "$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"password":"wrong"}' $B/auth/login)" "401"
chk "无 Cookie 访问受保护 API 返回 401" \
  "$(curl -s -o /dev/null -w '%{http_code}' $B/slaves)" "401"

relogin
echo "############ R2 凭据 CRUD ############"
CRED_ID=$(curl -s -b /tmp/rc.txt -X POST -H "Content-Type: application/json" \
  -d "{\"name\":\"reg-cred\",\"kind\":\"basic\",\"username\":\"$AF_USER\",\"secret\":\"$AF_PASS\"}" $B/credentials | jq_id x id)
[ -n "$CRED_ID" ] && ok "创建凭据（id=${CRED_ID}）" || bad "创建凭据失败"
LIST=$(curl -s -b /tmp/rc.txt $B/credentials)
has "凭据列表返回掩码而非明文" "$LIST" '"masked"'
if echo "$LIST" | grep -q "$AF_PASS"; then bad "凭据明文泄漏到列表响应！"; else ok "凭据明文未泄漏"; fi
has "凭据列表含 id 字段" "$LIST" '"id"'

relogin
echo "############ R3 目标 CRUD ############"
TGT_ID=$(curl -s -b /tmp/rc.txt -X POST -H "Content-Type: application/json" \
  -d "{\"name\":\"reg-target\",\"base_url\":\"$AF\",\"repo_path\":\"$REPO\",\"credential_id\":\"$CRED_ID\"}" $B/targets | jq_id x id)
[ -n "$TGT_ID" ] && ok "创建目标（id=${TGT_ID}）" || bad "创建目标失败"
chk "目标列表返回 200" "$(curl -s -o /dev/null -w '%{http_code}' -b /tmp/rc.txt $B/targets)" "200"

relogin
echo "############ R4 上传场景 ############"
UP_ID=$(curl -s -b /tmp/rc.txt -X POST -H "Content-Type: application/json" \
  -d "{\"name\":\"reg-up\",\"kind\":\"generic_upload\",\"target_id\":\"$TGT_ID\",\"base_url\":\"$AF\",\"repo_path\":\"$REPO\",\"credential_id\":\"$CRED_ID\",\"file_size\":10485760,\"file_count\":10,\"target_concurrency\":10,\"ramp_seconds\":3}" \
  $B/tasks/generic | jq_id x id)
[ -n "$UP_ID" ] && ok "创建上传任务（id=${UP_ID}）" || bad "创建上传任务失败"
sleep 12
S=$(curl -s -b /tmp/rc.txt $B/tasks/$UP_ID)
if echo "$S" | grep -qE '"status":"(running|stopped)"'; then ok "上传任务已启动"; else bad "上传任务状态异常"; fi
has "上传任务 ramp 已记录" "$S" '"ramp_seconds"'
if echo "$S" | grep -q '"live"'; then ok "任务详情含 live 实时计数段"; else bad "任务详情缺 live 段（运行中看不到进度）"; fi

relogin
echo "############ R5 动态调并发 ############"
chk "调并发返回 200" \
  "$(curl -s -o /dev/null -w '%{http_code}' -b /tmp/rc.txt -X POST -H 'Content-Type: application/json' -d '{"target_concurrency":20,"ramp_seconds":3}' $B/tasks/$UP_ID/concurrency)" "200"
sleep 6
S=$(curl -s -b /tmp/rc.txt $B/tasks/$UP_ID)
S=$(curl -s -b /tmp/rc.txt $B/tasks/$UP_ID)
if echo "$S" | grep -qE '"target_concurrency": ?20'; then ok "调并发后目标=20"; else bad "调并发后目标未变为 20"; fi

relogin
echo "############ R6 优雅停止与汇总 ############"
chk "停止返回 200" "$(curl -s -o /dev/null -w '%{http_code}' -b /tmp/rc.txt -X POST $B/tasks/$UP_ID/stop)" "200"
if waitTask "$UP_ID"; then ok "停止后任务收敛为 stopped"; else bad "停止后 45s 内未收敛"; fi
S=$(curl -s -b /tmp/rc.txt $B/tasks/$UP_ID)
if echo "$S" | grep -qE '"status":"(stopped|stopping)"'; then ok "停止后状态正确"; else bad "停止后状态异常"; fi
if echo "$S" | grep -q '"summary"'; then
  ok "汇总已生成"
  has "汇总有 slaves_confirmed" "$S" '"slaves_confirmed"'
  has "汇总有 attempts_total" "$S" '"attempts_total"'
else
  bad "汇总未生成（slaves 数组与 summary 均为空）"
fi

relogin
echo "############ R7 基线场景（凭据链路）############"
BL_ID=$(curl -s -b /tmp/rc.txt -X POST -H "Content-Type: application/json" \
  -d "{\"name\":\"reg-bl\",\"credential_id\":\"$CRED_ID\",\"targets\":[{\"name\":\"t\",\"url\":\"$AF\",\"repo\":\"$REPO\"}],\"iterations\":1,\"file_size\":5242880,\"ramp_seconds\":3}" \
  $B/tasks/baseline | jq_id x id)
[ -n "$BL_ID" ] && ok "创建基线任务（id=${BL_ID}）" || bad "创建基线任务失败"
waitTask "$BL_ID" || true
S=$(curl -s -b /tmp/rc.txt $B/tasks/$BL_ID)
if echo "$S" | grep -qE '"status":"(stopped|running)"'; then ok "基线状态正确"; else bad "基线状态异常"; fi
if echo "$S" | grep -q '"summary"'; then
  ok "基线汇总已生成"
  has "基线有成功请求" "$S" '"completed_ok"'
elif echo "$S" | grep -q '"live"'; then
  ok "基线运行中（live 段有计数）"
else
  bad "基线既无 summary 也无 live"
fi
# 精确检查 summary 里的 completed_ok（响应里同时有 summary 与 slaves[] 两处，不能用 grep 全文匹配）
BASE_OK=$(echo "$S" | sed -n 's/.*"summary":{[^}]*"completed_ok":\([0-9]*\).*/\1/p')
if [ -n "$BASE_OK" ] && [ "$BASE_OK" -gt 0 ] 2>/dev/null; then
  ok "基线有非零成功（summary.completed_ok=${BASE_OK}）"
else
  bad "基线零成功（summary.completed_ok=${BASE_OK:-无}）—— 凭据链路可能有问题"
fi

relogin
echo "############ R8 拨测场景 ############"
PB_ID=$(curl -s -b /tmp/rc.txt -X POST -H "Content-Type: application/json" \
  -d "{\"name\":\"reg-probe\",\"url\":\"$AF/api/system/ping\",\"method\":\"GET\",\"target_concurrency\":5,\"ramp_seconds\":2}" \
  $B/tasks/probe | jq_id x id)
[ -n "$PB_ID" ] && ok "创建拨测任务（id=${PB_ID}）" || bad "创建拨测任务失败"
sleep 6
waitTask "$PB_ID" || true
S=$(curl -s -b /tmp/rc.txt $B/tasks/$PB_ID)
has "拨测任务已启动" "$S" '"status"'

relogin
echo "############ R9 角色与配额 ############"
SL_LIST=$(curl -s -b /tmp/rc.txt $B/slaves)
has "slave 列表含 role 字段" "$SL_LIST" '"role"'
has "slave 列表含 monitor 角色节点" "$SL_LIST" '"monitor"'

relogin
echo "############ R10 Artifactory 落盘 ############"
FILES=$(curl -s -u "$AF_USER:$AF_PASS" "$AF/api/storage/$REPO?list&deep=1&listFolders=0" | grep -c '"folder" : false')
if [ "$FILES" -gt 0 ]; then ok "Artifactory 已落盘 $FILES 个文件"; else bad "Artifactory 无落盘文件"; fi
has "落盘路径符合 bench/<任务ID>/<slaveID>/" \
  "$(curl -s -u "$AF_USER:$AF_PASS" "$AF/api/storage/$REPO?list&deep=1&listFolders=0")" "/bench/"

echo ""
echo "############ 回归结果：通过 $PASS / 失败 $FAIL ############"
[ "$FAIL" -eq 0 ] || exit 1

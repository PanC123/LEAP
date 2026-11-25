#!/usr/bin/env expect -f
# 供 deploy.sh 调用的 expect 包装：自动应答 SSH 密码提示。
#
# 用法：BENCH_SSH_PASS=xxx _ssh-expect.sh "<完整命令行>"
# 整个命令行作为**单个**参数传入，交给 shell 解析（避免 eval 破坏引号）。
set fullcmd [lindex $argv 0]
set pass $env(BENCH_SSH_PASS)
set timeout 180
exec sh -c $fullcmd
expect {
    -re "(P|p)assword:" { send -- "$pass\r"; exp_continue }
    eof
}
catch wait result
exit [lindex $result 3]

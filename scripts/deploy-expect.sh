#!/usr/bin/env expect -f
# 用密码认证部署 bench 二进制到压测节点（供无免密 SSH 的环境使用）。
#
# 用法：
#   ./scripts/deploy-expect.sh <host> [local-binary] [password]
#
# 环境：
#   默认密码从环境变量 BENCH_SSH_PASS 读；也可作为第 3 个参数传入。
#   远端目录默认 /opt/bench，数据目录 /var/lib/bench。

set host [lindex $argv 0]
set bin  [lindex $argv 1]
set pass [lindex $argv 2]

if { $host eq "" } { puts stderr "用法: $0 <host> [binary] [password]"; exit 2 }
if { $bin eq "" } { set bin "dist/bench-linux-amd64" }
if { $pass eq "" } { set pass $env(BENCH_SSH_PASS) }
if { $pass eq "" } { puts stderr "!! 需要密码（参数或 BENCH_SSH_PASS）"; exit 2 }

set remote_dir "/opt/bench"
set data_dir   "/var/lib/bench"
set timeout 240

proc run {cmd} {
    spawn sh -c $cmd
    expect {
        -re "(P|p)assword:" { send -- "$::pass\r"; exp_continue }
        timeout { puts stderr "!! 超时: $cmd"; exit 1 }
        eof
    }
    catch wait result
    return [lindex $result 3]
}

# 上传到临时名再原子替换，避免中途留下半个二进制
set rc [run "scp -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null $bin root@$host:/tmp/bench.new"]
if { $rc != 0 } { puts stderr "!! 上传失败"; exit 1 }

set rc [run "ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null root@$host 'mkdir -p $remote_dir $data_dir && chmod +x /tmp/bench.new && mv -f /tmp/bench.new $remote_dir/bench && $remote_dir/bench --version && md5sum $remote_dir/bench'"]
if { $rc != 0 } { puts stderr "!! 安装失败"; exit 1 }
puts "  远端目录: $remote_dir"
puts "  数据目录: $data_dir"
puts "  部署完成"
exit 0

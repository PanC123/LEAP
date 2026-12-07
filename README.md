<p align="center">
  <img src="assets/logo.png" alt="LEAP — Artifactory Benchmark" width="260" />
</p>

<h1 align="center">LEAP</h1>

<p align="center">
  <strong>Distributed load testing &amp; observability for JFrog Artifactory</strong><br />
  <sub>Go · React · SQLite · SSE · single binary</sub>
</p>

<p align="center">
  <a href="#-中文">中文</a> ·
  <a href="#-english">English</a>
</p>

<p align="center">
  <img src="assets/screenshot.png" alt="LEAP dashboard" width="920" />
</p>

---

## 🇨🇳 中文

LEAP 是面向 JFrog Artifactory 的分布式压测与观测平台，用一套 WebUI 取代 JMeter + shell 脚本的拼装流程。
同一个二进制内置 **master**（调度、聚合、WebUI、SQLite）与 **slave**（压测执行、OS 指标采集），
无需 Nginx、无需额外数据库，部署即用。

### 特性

- **分布式调度**：1 个 master + N 个 slave；slave 主动外连，天然穿透 NAT / 防火墙。
- **平滑过渡**：运行中调整目标并发，各 slave 从自身当前实际并发出发，在过渡时长内线性爬升。
- **三种压测形态**：纯上传 / 纯下载 / 混合；上传支持「复用内容」和「每次唯一」，后者还可为每个请求生成独立文件名。
- **双语界面**：顶栏可切换中文 / English，语言偏好保存在浏览器；左上角固定显示 **LEAP**。
- **制品压测**：Maven、Npm、Python、Docker；导入 POM / package.json / package-lock.json / requirements.txt / 镜像列表，录制真实下载请求后回放。
- **基线测试**：并发固定为 1，逐目标串行，横向对比 LB 与各单点；
  目标可以直接从「已保存目标」中选择，自动带出地址、仓库与凭据。
- **HTTP 拨测**：任意 URL / 方法 / 请求头 / 请求体 + 并发；启动后与并发压测共用实时并发、TPS、带宽、延迟和 monitor 资源图表。
- **实时可视化**：SSE 推送，目标/实际并发、TPS 与失败率、双向带宽堆积图、延迟分位、monitor 节点资源与网卡图表。
- **monitor 角色**：装在 Artifactory 所在机器上，只采集 OS 指标、不压测，观察真实开销；
  `--disk` / `--nic` 可只统计指定物理磁盘（或 dm/LV） / 网卡。
- **三项限流**：文件就绪、磁盘水位、带宽迟滞带；只压低并发上限，不终止任务。
- **指标分层**：尝试级（每次 HTTP 尝试）+ 完成级（逻辑操作结果），失败率不被重试掩盖。
- **历史报告**：任务汇总、按 slave 拆分、时序回放，全部落 SQLite；支持单条/批量删除、按天清理，以及一键导出可交互的单页 HTML。
- **单任务保护**：同一时刻只允许一个任务运行；已有任务时启动按钮会被禁用。
- **工具配置**：Maven / npm / Python 的路径与 settings.xml 统一放在「系统 → 工具配置」，后续工具也能直接扩展。


> **延迟分位口径**：p50/p95/p99 由**所有压测 slave 的请求**合并进同一个 histogram 后计算
> （请求加权），不是各 slave p95 的算术平均。每次新任务开始时 master 会清空延迟
> histogram，旧任务的数据不会混入。单节点 p95 在「Slave 管理」页和历史报告的按 slave
> 汇总表中单独展示；历史回放优先使用采样点里保存的全局分位，旧报告回落到各 slave p95
> 的最大值。

### 架构

```text
                 SSE / REST
  Browser  ◄──────────────────►  master (Go + embedded WebUI)
                                     │  SQLite (modernc, pure Go)
                                     │  scheduler / aggregator / reports
                                     │
                         afb:// long-poll + JSON reports
                                     │
                    ┌────────────────┼────────────────┐
                    ▼                ▼                ▼
                 slave 1          slave 2          monitor
              (worker)          (worker)        (OS metrics only)
                    │                │
                    └──── HTTP(S) ───┴──────►  JFrog Artifactory
```

### 快速开始

**环境要求**：Go 1.23+；构建前端需要 Node.js 20+。

```bash
git clone https://github.com/PanC123/LEAP.git
cd LEAP

# 1. 构建（含前端）
make web
CGO_ENABLED=0 go build -o bench ./cmd/bench

# 2. 启动 master
./bench master --data-dir ./data --listen :8080

# 3. 用 master 设置页里的引导码启动 slave
./bench slave --connect 'afb://<bootstrap-token>@<master-host>:8080' \
  --data-dir ./data-slave

# 4. Artifactory 所在机器：只采集 OS 指标（可选 --disk / --nic 指定磁盘与网卡）
./bench monitor --connect 'afb://<bootstrap-token>@<master-host>:8080' \
  --data-dir ./data-monitor --disk /dev/nvme0n1 --nic bond0
```

打开 `http://<master-host>:8080/`，首次启动管理密码为 `password`，**登录后请立即修改**。
新 slave 默认是 `pending`，在「Slave 管理」页点「信任」后才会参与压测。

### 命令行参数

| 子命令 | 参数 | 说明 |
|---|---|---|
| master | `--data-dir` | 数据目录（SQLite + 运行状态），默认 `./data` |
| master | `--listen` | HTTP 监听地址，默认 `:8080` |
| master | `--trust-first` | 新接入的 slave 自动信任（仅建议内网可信环境） |
| master | `--log-level` / `--log-format` | `debug\|info\|warn\|error` / `text\|json` |
| slave | `--connect` | 连接串：`afb://<引导码或专属 token>@host:port` |
| slave | `--data-dir` | 数据目录（本地状态 + 文件池） |
| monitor | `--connect` / `--data-dir` / `--disk` / `--log-*` | 固定为 monitor 角色，只采集 OS 指标、不压测 |
| slave / monitor | `--disk <设备名>` | **只统计指定块设备**（如 `sda`、`nvme0n1`、`dm-35`、`/dev/mapper/<vg>-<lv>`）；不指定则汇总全部物理整盘，dm/LV 默认不参与汇总。仅影响磁盘指标 |
| slave / monitor | `--nic <网卡名>` | **只统计指定网卡**（如 `eth0`、`bond0`）；不指定则统计全部非 lo 网卡。影响 RX/TX 与网卡利用率 |
| slave | `--log-level` / `--log-format` | `debug\|info\|warn\|error` / `text\|json` |

> 角色由子命令决定：`bench slave` 固定为 worker，`bench monitor` 固定为 monitor；**不存在 `--role` 参数**。
>
> `--disk` 默认汇总**物理整盘**（`sda`、`nvme0n1` 等），不会把 dm/LV 和底层物理盘重复相加。
> 需要看某个 LVM 逻辑卷时，可显式传 `dm-35`、`/dev/dm-35`、`/dev/mapper/<vg>-<lv>` 或 `/dev/<vg>/<lv>`；
> 只影响磁盘读写/利用率/IOPS 的采集口径，CPU、内存、网卡指标不受影响。
>
> `--nic` 的接口名必须与 `ip link` / `/sys/class/net` 一致；网卡利用率 =
> (RX+TX)/链路速率，链路速率读自 `/sys/class/net/<iface>/speed`，bond 接口读不到时
> 回退为各 slave 速率之和。接口名写错时 slave 启动阶段直接报错。

### 从源码构建

```bash
make deps        # 安装前端依赖
make web         # 构建前端到 internal/webui/dist
make build       # 开发构建当前平台二进制到 dist/
make release     # 清理 dist/，生成 3 个发布二进制 + SHA256SUMS
make test        # go test ./...
make test-race   # go test -race ./...
```

`make release` 的 `dist/` 策略固定为：

```text
bench-linux-amd64
bench-linux-arm64
bench-darwin-arm64
SHA256SUMS
```

即**只生成三个二进制和一个校验文件**，不再生成版本化 tar.gz 或解包目录；每次打包前会清空 `dist/` 里的旧产物。`make build` 仅用于本机开发，不视为发布包。

产物是静态链接二进制，目标服务器无需安装 Go / Node / 数据库。

### 使用流程

1. 在「凭据与目标」创建 Artifactory 凭据（Basic / API Key / Token，密文存储）。
2. 创建目标（如 `http://artifactory.example.com/artifactory` + `bench-local` 仓库）。
3. 选择「并发压测 / 基线测试 / HTTP 拨测」，或进入「Maven 压测 / Npm 压测 / Python 压测 / Docker 压测」录制依赖并启动。
4. 在总览页观察并发、带宽、TPS、延迟与 monitor 资源曲线；在「历史报告」查看汇总，必要时一键导出 HTML。
5. 运行中可动态调整目标并发；同一时刻只允许一个任务。

> 压测会向 Artifactory 写入数据。请使用专门的 `bench-local` 之类的仓库，并自行清理。

### 制品压测

| 类型 | 录制方式 | master 依赖 |
| --- | --- | --- |
| Maven | POM / GAVC；`mvn dependency:go-offline` | `mvn` + JDK |
| Npm | `package-lock.json`，或 `package.json` 自动生成 lock | `npm` |
| Python | `requirements.txt`；`pip --dry-run --report` | `python3` + `pip`（建议 pip ≥ 22.2） |
| Docker | 每行一个镜像；Registry v2 API 录制 manifest/config/layers | 无需 docker daemon |

录制结果保存为 JSONL，可下载、导入或直接回放；回放只发 GET/HEAD，失败记录后继续，不重试。
Python 录制需要 pip 22.2+（`--dry-run` / `--report`）；旧版 pip 会返回明确提示，可在「工具配置」填写带新版 pip 的 python 路径（Python 3.8+）。
录制页可选择 Artifactory 凭据：凭据只注入与录制域名相同的主机，不写入 JSONL；回放页也可单独选择凭据。
Docker 录制直接调用 Registry v2，不需要 docker daemon；只支持 Bearer 认证，不支持需要 `docker login` 的交互式凭据。

### 上传模式

- **复用内容**（默认）：文件池按 slave 复用，速度快；同一文件第二次上传可能被 Artifactory 内容寻址去重，不产生真实写盘。
- **每次唯一**：客户端流式生成每次唯一的内容（前 32 字节随任务/槽位/时间变化），避免去重；不落盘、不断生成，适合测真实写入。
  该模式会持续上传，可能快速占满 Artifactory 存储；请使用短时任务并监控磁盘，不要对生产仓库长时间运行。
  勾选「每次唯一文件名」后每个请求会生成独立对象路径（如 `1-<时间戳>.data`），避免反复覆盖同一路径触发 Artifactory auto-trashcan；代价是对象数量快速增长，务必短时运行并清理测试路径。
  客户端造数据会占用少量 CPU（10 Gbps 下约 5% 单核），请结合 slave 的 CPU/磁盘曲线解读结果。

### 导出报告

在「历史报告」列表或详情页点击「导出 HTML」，会下载一个自包含的单页 HTML：
保留当前页面的汇总、表格和 ECharts 图表，tooltip/图例仍可交互；去掉应用侧栏、顶栏和操作按钮，适合归档或发给同事。
导出件不依赖网络，双击即可打开。

### 项目结构

```text
cmd/bench/          统一入口（master / slave / monitor）
internal/protocol/  协议 DTO（纯数据结构）
internal/metrics/   指标类型、histogram、/proc 采集
internal/master/    调度、聚合、任务、REST + SSE
internal/slave/     连接循环、ramp、并发执行器、文件池
internal/scenario/  场景与请求计划
internal/limiter/   三项限流
internal/storage/   SQLite 持久化
internal/webui/     内嵌前端产物、会话、SPA
web/                React + ECharts 前端源码
assets/             README 品牌资源
```

### 安全说明

- 本工具面向**内网**使用，当前版本不内置 TLS；如需公网访问，请在前面加 Nginx / Caddy 终结 TLS。
- Artifactory 凭据在 SQLite 中加密存储；WebUI 只展示掩码。
- 首次启动后请立即修改默认管理密码；不要将 `data/`、引导码或凭据提交到仓库。
- 仓库中不包含任何真实环境地址、账号或密码；示例统一使用 `artifactory.example.com`。

---

## 🇬🇧 English

LEAP is a distributed load-testing and observability platform for **JFrog Artifactory** — a Web UI
replacement for JMeter plus ad-hoc shell scripts. One binary contains the **master** (scheduler,
metrics aggregation, Web UI, SQLite), the **slave** (load generation and OS metrics) and the optional
**monitor** role. No Nginx, no external database, no runtime dependencies.

### Highlights

- **Distributed by design** — one master + N slaves; slaves dial out, so NAT/firewalls are fine.
- **Smooth ramp** — change target concurrency at runtime; every slave starts from its own current
  actual concurrency and interpolates over the configured ramp window.
- **Upload / download / mixed** — one concurrency slot per file; uploads can reuse content or stream unique content, with an optional unique path per request.
- **Bilingual UI** — switch Chinese / English from the top bar; the preference is stored in the browser. **LEAP** is shown at the top-left.
- **Baseline** — concurrency fixed at 1, targets executed serially, to compare a load balancer
  against individual nodes. Targets can be picked from saved endpoints (URL, repo and credential
  are filled automatically).
- **HTTP probe** — any URL/method/headers/body with concurrency; live concurrency, TPS,
  latency, bandwidth and monitor-node charts, just like the load-test page.
- **Live dashboards** — SSE push: target/actual concurrency, TPS and failure rate, signed stacked
  bandwidth, latency percentiles, monitor-node resource and NIC charts.
- **Monitor role** — install on the Artifactory host to collect OS metrics only, without load;
  use `--disk` / `--nic` to restrict disk / NIC metrics to one device.
- **Three local limits** — file readiness, disk watermark, bandwidth hysteresis. They cap
  concurrency growth; they never kill a running task.
- **Two metric layers** — attempt-level (every HTTP attempt) and completion-level (logical
  operation), so retries cannot hide the real failure rate.
- **Reports** — per-task summary, per-slave breakdown and time-series replay in SQLite; delete
  individually or in bulk, clean by age, and export an interactive single-page HTML.
- **One task at a time** — the UI disables start buttons while another task is running.
- **Tools configuration** — Maven/npm/Python paths and settings.xml live under **System → Tools**,
  ready for more artifact types.


> **Latency percentiles**: p50/p95/p99 are computed from one histogram containing attempts from
> **all load-generating slaves** (request-weighted), not an average of per-slave p95 values.
> The master clears its latency histograms at the start of every task, so previous tasks cannot
> leak into the current p95. Per-slave p95 is shown separately on the Slaves page and in the
> per-slave table of historical reports. Historical replay prefers the global percentile stored
> with each sample; older reports fall back to the maximum per-slave p95.

### Quick start

**Requirements**: Go 1.23+; Node.js 20+ to build the frontend.

```bash
git clone https://github.com/PanC123/LEAP.git
cd LEAP

# 1. build the frontend
make web
CGO_ENABLED=0 go build -o bench ./cmd/bench

# 2. start the master
./bench master --data-dir ./data --listen :8080

# 3. start a worker
./bench slave --connect 'afb://<bootstrap-token>@<master-host>:8080' \
  --data-dir ./data-slave

# 4. on the Artifactory host: metrics only (optional --disk / --nic)
./bench monitor --connect 'afb://<bootstrap-token>@<master-host>:8080' \
  --data-dir ./data-monitor --disk /dev/nvme0n1 --nic bond0
```

Open `http://<master-host>:8080/`. The first-run admin password is `password` — **change it
immediately**. New slaves stay `pending` until trusted on the **Slaves** page.

### CLI flags

| Command | Flag | Description |
|---|---|---|
| master | `--data-dir` | Data directory (SQLite + runtime state), default `./data` |
| master | `--listen` | HTTP listen address, default `:8080` |
| master | `--trust-first` | Auto-trust newly registered slaves (trusted networks only) |
| master | `--log-level` / `--log-format` | `debug\|info\|warn\|error` / `text\|json` |
| slave | `--connect` | `afb://<bootstrap-or-slave-token>@host:port` |
| slave | `--data-dir` | Data directory (local state + file pool) |
| monitor | `--connect` / `--data-dir` / `--disk` / `--log-*` | Fixed monitor role: OS metrics only, never generates load |
| slave / monitor | `--disk <device>` | **Collect disk metrics for one block device** (e.g. `sda`, `nvme0n1`, `dm-35`, `/dev/mapper/<vg>-<lv>`). Default: all physical whole disks; dm/LV devices are excluded from the default sum. Only affects disk metrics |
| slave / monitor | `--nic <interface>` | **Collect network metrics for one interface only** (e.g. `eth0`, `bond0`). Default: all non-loopback interfaces. Affects RX/TX and NIC utilization |
| slave | `--log-level` / `--log-format` | `debug\|info\|warn\|error` / `text\|json` |

> The role is determined by the subcommand: `bench slave` is always a worker, `bench monitor` is always
> a monitor. There is **no `--role` flag**.
>
> `--disk` accepts a whole device (`sda`, not `sda1`; `nvme0n1`, not `nvme0n1p1`) or an explicit
> dm/LV (`dm-35`, `/dev/dm-35`, `/dev/mapper/<vg>-<lv>`, `/dev/<vg>/<lv>`). By default only physical
> whole disks are summed; dm/LV devices are excluded to avoid double counting. It only changes disk
> metrics (throughput, utilization, IOPS); CPU, memory and NIC metrics are unaffected.
>
> `--nic` must match an interface from `ip link` / `/sys/class/net`. NIC utilization is
> `(RX+TX)/link speed`, where link speed comes from `/sys/class/net/<iface>/speed`; for a
> bond interface it falls back to the sum of its slaves' speeds. A wrong interface name
> fails at slave startup.

### Build from source

```bash
make deps        # install frontend dependencies
make web         # build frontend into internal/webui/dist
make build       # development build into dist/
make release     # clean dist/, build 3 release binaries + SHA256SUMS
make test        # go test ./...
make test-race   # go test -race ./...
```

`make release` always produces exactly these `dist/` files:

```text
bench-linux-amd64
bench-linux-arm64
bench-darwin-arm64
SHA256SUMS
```

No versioned tar.gz or unpacked directories, and old `dist/` contents are removed before each release. `make build` is a local development build, not a release artifact.

The output is a statically linked binary; target hosts need no Go, Node or database.

### Workflow

1. Create an Artifactory credential (Basic / API key / Token; encrypted at rest).
2. Create a target, e.g. `http://artifactory.example.com/artifactory` with repo `bench-local`.
3. Pick **Concurrent**, **Baseline** or **HTTP Probe**, fill in the form and start.
4. Watch concurrency, bandwidth, TPS, latency and monitor-node resources on the dashboard; inspect
   summaries under **Reports**, and export a single-page HTML when you need to share one.
5. Adjust target concurrency live. Only one task may run at a time.

> Tests write data to Artifactory. Use a dedicated repository (e.g. `bench-local`) and clean it up
> yourself. File contents are reused per slave; from the second run Artifactory's content-addressed
> storage may deduplicate them — the UI warns about this.

### Export reports

Use **Export HTML** on the report list or detail page to download a self-contained single-page
report. It keeps the current summary, tables and interactive ECharts charts (tooltip and legend
still work), removes the app sidebar, top bar and action controls, and needs no network access.

### Project layout

```text
cmd/bench/          unified entrypoint (master / slave / monitor)
internal/protocol/  wire DTOs
internal/metrics/   metric types, histograms, /proc collector
internal/master/    scheduler, aggregator, tasks, REST + SSE
internal/slave/     connection loop, ramp, executor, file pool
internal/scenario/  scenario and request plans
internal/limiter/   file / disk / bandwidth limits
internal/storage/   SQLite persistence
internal/webui/     embedded frontend, sessions, SPA
web/                React + ECharts frontend
assets/             README brand assets
```

### Security

- Intended for **trusted networks**. TLS is not built in yet; put Nginx/Caddy in front for public
  exposure.
- Artifactory credentials are encrypted in SQLite; the Web UI shows masks only.
- Change the default admin password on first login. Never commit `data/`, bootstrap tokens or
  credentials.
- This repository contains no real hosts, accounts or passwords; examples use
  `artifactory.example.com`.

---

<p align="center"><sub>LEAP · Artifactory Benchmark</sub></p>

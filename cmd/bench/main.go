// Command bench 是 Artifactory Benchmark 的统一入口。
//
// 同一个二进制有两种角色：
//   - bench master：调度、聚合、报告与 WebUI；
//   - bench slave：执行压测、采集与上报指标。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/PanC123/LEAP/internal/master"
	"github.com/PanC123/LEAP/internal/slave"
)

// version 由 Makefile 通过 -ldflags "-X main.version=..." 注入。
var version = "dev"

// ErrUsage 表示命令行用法错误。
var ErrUsage = errors.New("命令行用法错误")

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

// run 解析命令行并分派到对应角色。
func run(args []string) error {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return fmt.Errorf("%w: 必须指定子命令 master、slave 或 monitor", ErrUsage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return nil
	case "-v", "--version", "version":
		fmt.Println(version)
		return nil
	case "master":
		return runMaster(args[1:])
	case "slave":
		return runSlave(args[1:])
	case "monitor":
		return runMonitor(args[1:])
	default:
		printUsage(os.Stderr)
		return fmt.Errorf("%w: 未知子命令 %q", ErrUsage, args[0])
	}
}

// masterOptions 是 master 子命令的解析结果。
type masterOptions struct {
	DataDir    string
	Listen     string
	LogLevel   string
	LogFormat  string
	TrustFirst bool
}

// slaveOptions 是 slave 子命令的解析结果。
type slaveOptions struct {
	Connect   string
	DataDir   string
	Role      string
	LogLevel  string
	LogFormat string
	// Disk 是要监控的物理磁盘设备名（如 sda）；空 = 统计全部物理磁盘。
	Disk string
	// NIC 是要监控的网卡名（如 eth0、bond0）；空 = 统计全部非 lo 网卡。
	NIC string
}

// parseMasterFlags 解析 master 子命令的参数。
func parseMasterFlags(args []string) (masterOptions, error) {
	opts := masterOptions{}
	fs := flag.NewFlagSet("master", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&opts.DataDir, "data-dir", "./data", "数据目录（存放 SQLite 与运行状态）")
	fs.StringVar(&opts.Listen, "listen", master.DefaultListen, "HTTP 监听地址")
	fs.StringVar(&opts.LogLevel, "log-level", "info", "日志级别：debug|info|warn|error")
	fs.StringVar(&opts.LogFormat, "log-format", "text", "日志格式：text|json")
	fs.BoolVar(&opts.TrustFirst, "trust-first", false, "新接入的 slave 自动信任（内网可信场景）")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, fmt.Errorf("%w: master 不接受位置参数", ErrUsage)
	}
	return opts, nil
}

// parseSlaveFlags 解析 slave 子命令的参数。
//
// 角色由子命令决定：slave = worker，monitor = monitor；不再提供 --role。
func parseSlaveFlags(args []string) (slaveOptions, error) {
	return parseRoleFlags(args, "slave", "worker")
}

// parseMonitorFlags 解析 monitor 子命令的参数（角色固定为 monitor）。
func parseMonitorFlags(args []string) (slaveOptions, error) {
	return parseRoleFlags(args, "monitor", "monitor")
}

// parseRoleFlags 解析 slave / monitor 共用的参数。
//
// role 由调用方按子命令固定，**不注册 --role**：角色是子命令语义的一部分，
// 允许覆盖会带来 `bench monitor --role worker` 这种自相矛盾的组合。
func parseRoleFlags(args []string, command, role string) (slaveOptions, error) {
	opts := slaveOptions{Role: role}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&opts.Connect, "connect", "", "连接串：afb://<引导码或 token>@<master>:<port>")
	fs.StringVar(&opts.DataDir, "data-dir", "./data-slave", "数据目录（存放本地状态与文件池）")
	fs.StringVar(&opts.LogLevel, "log-level", "info", "日志级别：debug|info|warn|error")
	fs.StringVar(&opts.LogFormat, "log-format", "text", "日志格式：text|json")
	fs.StringVar(&opts.Disk, "disk", "", "要监控的块设备名（如 sda、dm-35、/dev/mapper/<vg>-<lv>）；不指定则汇总全部物理磁盘")
	fs.StringVar(&opts.NIC, "nic", "", "要监控的网卡名（如 eth0、bond0）；不指定则统计全部非 lo 网卡")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, fmt.Errorf("%w: %s 不接受位置参数", ErrUsage, command)
	}
	if opts.Connect == "" {
		return opts, fmt.Errorf("%w: 必须指定 --connect", ErrUsage)
	}
	return opts, nil
}

// runMaster 运行 master 角色。
func runMaster(args []string) error {
	opts, err := parseMasterFlags(args)
	if err != nil {
		return err
	}
	logger, err := setupLogger(opts.LogLevel, opts.LogFormat)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	m, err := master.New(master.Config{
		DataDir:    opts.DataDir,
		Listen:     opts.Listen,
		LogLevel:   opts.LogLevel,
		LogFormat:  opts.LogFormat,
		TrustFirst: opts.TrustFirst,
		Version:    version,
	})
	if err != nil {
		return err
	}
	return m.Run(ctx)
}

// runSlave 运行 slave 角色（压测节点）。
func runSlave(args []string) error {
	opts, err := parseSlaveFlags(args)
	if err != nil {
		return err
	}
	return runSlaveAgent(opts)
}

// runMonitor 运行 monitor 角色（只采集 OS 指标，不压测）。
func runMonitor(args []string) error {
	opts, err := parseMonitorFlags(args)
	if err != nil {
		return err
	}
	return runSlaveAgent(opts)
}

// runSlaveAgent 是 slave / monitor 共用启动逻辑。
func runSlaveAgent(opts slaveOptions) error {
	logger, err := setupLogger(opts.LogLevel, opts.LogFormat)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	agent, err := slave.NewAgent(slave.AgentConfig{
		DataDir:    opts.DataDir,
		Connection: opts.Connect,
		Role:       opts.Role,
		LogLevel:   opts.LogLevel,
		Disk:       opts.Disk,
		NIC:        opts.NIC,
		Version:    version,
	})
	if err != nil {
		return err
	}
	return agent.Run(ctx)
}

// setupLogger 按级别与格式初始化 slog。
func setupLogger(level, format string) (*slog.Logger, error) {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "", "info":
		lvl = slog.LevelInfo
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		return nil, fmt.Errorf("未知的日志级别: %q", level)
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if strings.ToLower(format) == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts)), nil
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts)), nil
}

// printUsage 打印用法说明。
func printUsage(w *os.File) {
	fmt.Fprintln(w, `bench —— Artifactory 分布式压力测试工具

用法：
  bench master  [选项]    启动 master（调度 + WebUI）
  bench slave   [选项]    启动 slave（压测节点）
  bench monitor [选项]    启动 monitor（只采集 OS 指标，不压测）
  bench --version         打印版本号
  bench --help            打印本帮助

master 选项：
  --data-dir <目录>       数据目录（默认 ./data）
  --listen <地址>         HTTP 监听地址（默认 :8080）
  --log-level <级别>      debug|info|warn|error（默认 info）
  --log-format <格式>     text|json（默认 text）
  --trust-first           新接入的 slave 自动信任

slave 选项（固定 worker 角色）：
  --connect <连接串>      afb://<引导码>@<master>:<port>
  --data-dir <目录>       数据目录（默认 ./data-slave）
  --disk <设备名>         只监控指定块设备（如 sda、dm-35、/dev/mapper/vg-lv）；不指定则汇总全部物理盘
  --nic <网卡名>          只监控指定网卡（如 eth0、bond0）；不指定则统计全部非 lo 网卡
  --log-level <级别>      debug|info|warn|error（默认 info）
  --log-format <格式>     text|json（默认 text）

monitor 选项（固定 monitor 角色）：
  --connect <连接串>      afb://<引导码>@<master>:<port>
  --data-dir <目录>       数据目录（默认 ./data-slave）
  --disk <设备名>         只监控指定块设备（如 sda、dm-35、/dev/mapper/vg-lv）；不指定则汇总全部物理盘
  --nic <网卡名>          只监控指定网卡（如 eth0、bond0）；不指定则统计全部非 lo 网卡
  --log-level <级别>      debug|info|warn|error（默认 info）
  --log-format <格式>     text|json（默认 text）`)
}

package main

import (
	"errors"
	"flag"
	"os"
	"testing"
)

func TestRunWithoutSubcommandFails(t *testing.T) {
	err := run(nil)
	if err == nil {
		t.Fatal("无子命令时应返回错误")
	}
	if !errors.Is(err, ErrUsage) {
		t.Errorf("错误 = %v, 期望 ErrUsage", err)
	}
}

func TestRunUnknownSubcommandFails(t *testing.T) {
	err := run([]string{"bogus"})
	if err == nil {
		t.Fatal("未知子命令应返回错误")
	}
	if !errors.Is(err, ErrUsage) {
		t.Errorf("错误 = %v, 期望 ErrUsage", err)
	}
}

func TestRunHelpAndVersion(t *testing.T) {
	if err := run([]string{"--help"}); err != nil {
		t.Errorf("--help 应正常返回，实际 %v", err)
	}
	if err := run([]string{"--version"}); err != nil {
		t.Errorf("--version 应正常返回，实际 %v", err)
	}
	if version == "" {
		t.Error("version 不应为空")
	}
}

func TestParseMasterFlags(t *testing.T) {
	opts, err := parseMasterFlags([]string{
		"--data-dir", "/tmp/afb", "--listen", "127.0.0.1:9000",
		"--log-level", "debug", "--log-format", "json", "--trust-first",
	})
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if opts.DataDir != "/tmp/afb" || opts.Listen != "127.0.0.1:9000" {
		t.Errorf("解析结果 = %+v", opts)
	}
	if opts.LogLevel != "debug" || opts.LogFormat != "json" || !opts.TrustFirst {
		t.Errorf("解析结果 = %+v", opts)
	}
}

func TestParseMasterFlagsDefaults(t *testing.T) {
	opts, err := parseMasterFlags(nil)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if opts.Listen == "" || opts.DataDir == "" {
		t.Errorf("默认值缺失: %+v", opts)
	}
	if opts.TrustFirst {
		t.Error("trust-first 默认应为 false")
	}
}

func TestParseMasterFlagsRejectsPositionalArgs(t *testing.T) {
	if _, err := parseMasterFlags([]string{"extra"}); err == nil {
		t.Fatal("位置参数应返回错误")
	}
}

func TestParseSlaveFlags(t *testing.T) {
	opts, err := parseSlaveFlags([]string{
		"--connect", "afb://tok@127.0.0.1:8080", "--data-dir", "/tmp/slave",
	})
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if opts.Connect != "afb://tok@127.0.0.1:8080" || opts.Role != "worker" {
		t.Errorf("解析结果 = %+v（slave 角色应固定为 worker）", opts)
	}
}

func TestParseMonitorFlags(t *testing.T) {
	opts, err := parseMonitorFlags([]string{
		"--connect", "afb://tok@127.0.0.1:8080",
		"--data-dir", "/tmp/monitor",
		"--disk", "/dev/nvme0n1",
		"--nic", "bond0",
	})
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if opts.Role != "monitor" {
		t.Errorf("Role = %q, 期望 monitor", opts.Role)
	}
	if opts.Disk != "/dev/nvme0n1" {
		t.Errorf("Disk = %q", opts.Disk)
	}
	if opts.NIC != "bond0" {
		t.Errorf("NIC = %q", opts.NIC)
	}
	if opts.DataDir != "/tmp/monitor" {
		t.Errorf("DataDir = %q", opts.DataDir)
	}
}

func TestParseMonitorFlagsDoesNotAcceptRole(t *testing.T) {
	// monitor 子命令的角色是固定的，传 --role 应被视为未知参数，避免自相矛盾。
	if _, err := parseMonitorFlags([]string{
		"--connect", "afb://tok@127.0.0.1:8080", "--role", "worker",
	}); err == nil {
		t.Fatal("monitor 不接受 --role")
	}
}

func TestParseMonitorFlagsRequiresConnect(t *testing.T) {
	if _, err := parseMonitorFlags(nil); err == nil {
		t.Fatal("缺少 --connect 应返回错误")
	}
}

func TestParseSlaveFlagsRequiresConnect(t *testing.T) {
	if _, err := parseSlaveFlags(nil); err == nil {
		t.Fatal("缺少 --connect 应返回错误")
	}
}

func TestParseSlaveFlagsDoesNotAcceptRole(t *testing.T) {
	// 角色由子命令决定，slave 不接受 --role。
	if _, err := parseSlaveFlags([]string{
		"--connect", "afb://tok@h:1", "--role", "monitor",
	}); err == nil {
		t.Fatal("slave 不接受 --role")
	}
}

func TestSetupLogger(t *testing.T) {
	for _, level := range []string{"debug", "info", "warn", "error"} {
		for _, format := range []string{"text", "json"} {
			if _, err := setupLogger(level, format); err != nil {
				t.Errorf("setupLogger(%s,%s) 失败: %v", level, format, err)
			}
		}
	}
	if _, err := setupLogger("bogus", "text"); err == nil {
		t.Error("未知日志级别应返回错误")
	}
}

func TestPrintUsageWritesToFile(t *testing.T) {
	// printUsage 写入 os.Stderr/Stdout，这里只验证不会 panic。
	printUsage(os.Stdout)
}

func TestFlagHelpIsNotUsageError(t *testing.T) {
	_, err := parseMasterFlags([]string{"--help"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help 应返回 flag.ErrHelp，实际 %v", err)
	}
}

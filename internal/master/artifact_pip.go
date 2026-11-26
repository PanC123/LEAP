package master

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
)

type pipReport struct {
	Install []struct {
		DownloadInfo struct {
			URL string `json:"url"`
		} `json:"download_info"`
	} `json:"install"`
}

// recordPip 用 pip 的 dry-run report 解析全部下载 URL，再逐个请求。
// 这样不依赖 Artifactory 私有格式，兼容 pypi 和虚拟仓库。
func (m *artifactManager) recordPip(ctx context.Context, rec *artifactRecorder, requirements, indexURL string, cred *protocol.CredentialSpec) error {
	if strings.TrimSpace(requirements) == "" {
		return errors.New("requirements.txt 内容为空")
	}
	if indexURL == "" {
		indexURL = "https://pypi.org/simple"
	}
	fetchURL := indexURL
	trustedHost := ""
	if cred != nil {
		if u, err := url.Parse(indexURL); err == nil && u.Host != "" {
			trustedHost = u.Hostname()
			if cred.Kind == "basic" {
				u.User = url.UserPassword(cred.Username, cred.Secret)
				fetchURL = u.String()
			}
		}
	}
	dir, err := os.MkdirTemp("", "leap-pip-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	reqPath := filepath.Join(dir, "requirements.txt")
	reportPath := filepath.Join(dir, "report.json")
	if err := os.WriteFile(reqPath, []byte(requirements), 0o600); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	python := m.setting("python_path", "python3")
	if out, err := exec.CommandContext(ctx, python, "-m", "pip", "--version").Output(); err == nil {
		fields := strings.Fields(string(out))
		if len(fields) >= 2 {
			parts := strings.SplitN(fields[1], ".", 3)
			if len(parts) >= 2 {
				major, _ := strconv.Atoi(parts[0])
				minor, _ := strconv.Atoi(parts[1])
				if major < 22 || (major == 22 && minor < 2) {
					return fmt.Errorf("pip 版本过旧（%s），--report 需要 pip >= 22.2；请升级 pip 或配置更新的 python3", fields[1])
				}
			}
		}
	}
	args := []string{"-m", "pip", "install", "--dry-run", "--ignore-installed", "--no-input",
		"--disable-pip-version-check", "--no-cache-dir", "--prefer-binary",
		"--report", reportPath, "-r", reqPath}
	env := append(os.Environ(), "PIP_DISABLE_PIP_VERSION_CHECK=1")
	// 凭据通过环境变量传入，避免出现在进程参数和错误日志里。
	if fetchURL != indexURL {
		env = append(env, "PIP_INDEX_URL="+fetchURL)
	} else {
		args = append(args, "--index-url", indexURL)
	}
	if strings.HasPrefix(fetchURL, "http://") && trustedHost != "" {
		args = append(args, "--trusted-host", trustedHost)
	}
	cmd := exec.CommandContext(runCtx, python, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pip 解析依赖失败: %w: %s", err, tailString(string(out), 1500))
	}
	raw, err := os.ReadFile(reportPath)
	if err != nil {
		return fmt.Errorf("pip 没有生成报告: %w", err)
	}
	var report pipReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return fmt.Errorf("解析 pip 报告失败: %w", err)
	}
	unique := map[string]struct{}{}
	for _, item := range report.Install {
		u := strings.TrimSpace(item.DownloadInfo.URL)
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			unique[u] = struct{}{}
		}
	}
	if len(unique) == 0 {
		return errors.New("pip 报告中没有可下载的 http(s) 包地址")
	}
	urls := make([]string, 0, len(unique))
	for u := range unique {
		urls = append(urls, u)
	}
	sort.Strings(urls)
	headers := map[string]string{"Accept": "application/octet-stream"}
	for _, u := range urls {
		if _, _, _, err := rec.Fetch(ctx, http.MethodGet, u, headers, false); err != nil {
			return fmt.Errorf("下载 Python 包失败: %w", err)
		}
	}
	return nil
}

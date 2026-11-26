package master

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/storage"
)

const (
	artifactNpm    = "npm"
	artifactPip    = "pip"
	artifactDocker = "docker"
)

var artifactTools = map[string]string{
	artifactNpm:    "Npm",
	artifactPip:    "Python",
	artifactDocker: "Docker",
}

func validArtifactTool(tool string) bool { _, ok := artifactTools[tool]; return ok }

// artifactRequestLine 是一条录制请求。字段与 Maven 的 JSONL 保持一致，
// 这样回放端不需要为每种制品单独实现一套执行器。
type artifactRequestLine struct {
	Type    string            `json:"type"`
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Status  int               `json:"status,omitempty"`
	Bytes   int64             `json:"bytes,omitempty"`
	Ms      int64             `json:"ms,omitempty"`
}

// artifactManager 负责 Npm/Python/Docker 的依赖录制。
// 同一时间只允许一个录制，避免多个包管理器同时写同一个临时缓存。
type artifactManager struct {
	store  *storage.Store
	dir    string
	mu     sync.Mutex
	active string
}

func newArtifactManager(store *storage.Store, dataDir string) (*artifactManager, error) {
	dir := filepath.Join(dataDir, "artifacts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建制品录制目录失败: %w", err)
	}
	return &artifactManager{store: store, dir: dir}, nil
}

func (m *artifactManager) setting(key, fallback string) string {
	if v, err := m.store.GetSetting(key); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

type artifactStartRequest struct {
	Tool         string `json:"tool"`
	Name         string `json:"name"`
	Domain       string `json:"domain"`
	Source       string `json:"source"`
	Content      string `json:"content"`
	CredentialID string `json:"credential_id"`
}

func (m *artifactManager) Start(ctx context.Context, req artifactStartRequest, cred *protocol.CredentialSpec) (string, error) {
	tool := strings.TrimSpace(req.Tool)
	if !validArtifactTool(tool) {
		return "", errors.New("不支持的制品类型")
	}
	if strings.TrimSpace(req.Content) == "" {
		return "", errors.New("缺少依赖文件内容")
	}
	if len(req.Content) > 4<<20 {
		return "", errors.New("依赖文件超过 4MB")
	}
	domain := strings.TrimSpace(req.Domain)
	if domain != "" {
		if !strings.HasPrefix(domain, "http://") && !strings.HasPrefix(domain, "https://") {
			domain = "https://" + strings.TrimSuffix(domain, "/")
		}
		domain = strings.TrimSuffix(domain, "/")
	}
	if req.Name == "" {
		req.Name = artifactTools[tool] + " 依赖录制"
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "auto"
	}

	m.mu.Lock()
	if m.active != "" {
		id := m.active
		m.mu.Unlock()
		return "", fmt.Errorf("已有制品录制正在进行（%s），请稍后再试", id)
	}
	id := tool + "_" + fmt.Sprintf("%d", time.Now().UnixNano())
	m.active = id
	m.mu.Unlock()

	path := filepath.Join(m.dir, id+".jsonl")
	rec := storage.ArtifactRecording{
		ID: id, Tool: tool, Name: strings.TrimSpace(req.Name), Domain: domain,
		Source: source, Status: "recording", FilePath: path,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := m.store.UpsertArtifactRecording(rec); err != nil {
		m.clearActive(id)
		return "", err
	}

	go m.run(id, tool, domain, source, req.Content, path, cred)
	return id, nil
}

func (m *artifactManager) clearActive(id string) {
	m.mu.Lock()
	if m.active == id {
		m.active = ""
	}
	m.mu.Unlock()
}

func (m *artifactManager) run(id, tool, domain, source, content, path string, cred *protocol.CredentialSpec) {
	rec, _ := m.store.GetArtifactRecording(id)
	finish := func(err error, count int) {
		rec.Status = "ready"
		if err != nil {
			rec.Status = "failed"
			rec.Error = err.Error()
		}
		rec.RequestCount = count
		rec.UpdatedAt = time.Now().UTC()
		_ = m.store.UpsertArtifactRecording(rec)
		m.clearActive(id)
	}

	recorder, err := newArtifactRecorder(path, cred, domain)
	if err != nil {
		finish(err, 0)
		return
	}
	defer recorder.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	switch tool {
	case artifactNpm:
		err = m.recordNpm(ctx, recorder, content, domain, source, cred)
	case artifactPip:
		err = m.recordPip(ctx, recorder, content, domain, cred)
	case artifactDocker:
		err = m.recordDocker(ctx, recorder, content, domain, cred)
	}
	if err == nil && recorder.Count() == 0 {
		err = errors.New("录制没有产生任何请求")
	}
	finish(err, recorder.Count())
}

func (m *artifactManager) recordingPath(tool, id string) (string, error) {
	rec, err := m.store.GetArtifactRecording(id)
	if err != nil {
		return "", err
	}
	if rec.Tool != tool {
		return "", errors.New("录制类型不匹配")
	}
	return rec.FilePath, nil
}

func (m *artifactManager) GetRecording(tool, id string) (storage.ArtifactRecording, error) {
	rec, err := m.store.GetArtifactRecording(id)
	if err != nil {
		return rec, err
	}
	if rec.Tool != tool {
		return rec, errors.New("录制类型不匹配")
	}
	return rec, nil
}

func (m *artifactManager) ListRecordings(tool string) ([]storage.ArtifactRecording, error) {
	return m.store.ListArtifactRecordings(tool)
}

func (m *artifactManager) DeleteRecording(tool, id string) error {
	rec, err := m.GetRecording(tool, id)
	if err != nil {
		return err
	}
	if rec.Status == "recording" {
		return errors.New("录制尚未完成，不能删除")
	}
	if err := os.Remove(rec.FilePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return m.store.DeleteArtifactRecording(id)
}

func (m *artifactManager) ReadRequests(tool, id string) ([]artifactRequestLine, error) {
	path, err := m.recordingPath(tool, id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []artifactRequestLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		var line artifactRequestLine
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			continue
		}
		if line.Type == "request" && line.URL != "" {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}

// ParseArtifactRequest 把录制行转成可回放的 GET/HEAD 请求。
func ParseArtifactRequest(line artifactRequestLine) (string, string, map[string]string, error) {
	method := strings.ToUpper(strings.TrimSpace(line.Method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodHead {
		return "", "", nil, fmt.Errorf("不支持的请求方法 %s", method)
	}
	u := strings.TrimSpace(line.URL)
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return "", "", nil, fmt.Errorf("非法 URL %q", u)
	}
	headers := sanitizeHeaders(line.Headers)
	return method, u, headers, nil
}

func (m *artifactManager) ImportRecording(tool, name, domain, content string) (string, error) {
	if !validArtifactTool(tool) {
		return "", errors.New("不支持的制品类型")
	}
	var lines []artifactRequestLine
	for _, raw := range strings.Split(content, "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var line artifactRequestLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			continue
		}
		if line.Type != "request" || line.URL == "" {
			continue
		}
		if _, _, _, err := ParseArtifactRequest(line); err != nil {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "", errors.New("请求文件中没有可回放的 GET/HEAD 请求")
	}
	id := tool + "_import_" + fmt.Sprintf("%d", time.Now().UnixNano())
	path := filepath.Join(m.dir, id+".jsonl")
	if err := writeArtifactLines(path, lines); err != nil {
		return "", err
	}
	rec := storage.ArtifactRecording{
		ID: id, Tool: tool, Name: strings.TrimSpace(name), Domain: strings.TrimSpace(domain),
		Source: "import", Status: "ready", RequestCount: len(lines), FilePath: path,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if rec.Name == "" {
		rec.Name = artifactTools[tool] + " 导入录制"
	}
	if err := m.store.UpsertArtifactRecording(rec); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return id, nil
}

func writeArtifactLines(path string, lines []artifactRequestLine) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, line := range lines {
		b, _ := json.Marshal(line)
		if _, err := w.Write(append(b, '\n')); err != nil {
			return err
		}
	}
	return w.Flush()
}

// artifactRecorder 把实际下载到的请求写入 JSONL。
type artifactRecorder struct {
	mu       sync.Mutex
	file     *os.File
	writer   *bufio.Writer
	client   *http.Client
	seen     map[string]struct{}
	count    int
	cache    map[string][]byte
	auth     map[string]string
	authHost string
}

func newArtifactRecorder(path string, cred *protocol.CredentialSpec, domain string) (*artifactRecorder, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	auth, authHost := recordingAuth(cred, domain)
	return &artifactRecorder{
		file:     f,
		writer:   bufio.NewWriter(f),
		client:   &http.Client{Timeout: 20 * time.Minute},
		seen:     make(map[string]struct{}),
		cache:    make(map[string][]byte),
		auth:     auth,
		authHost: authHost,
	}, nil
}

// recordingAuth 只把凭据用于录制目标所在的同一个 host，避免把凭据发给 CDN。
func recordingAuth(cred *protocol.CredentialSpec, domain string) (map[string]string, string) {
	if cred == nil || strings.TrimSpace(domain) == "" {
		return nil, ""
	}
	u, err := url.Parse(domain)
	if err != nil || u.Host == "" {
		return nil, ""
	}
	headers := map[string]string{}
	switch cred.Kind {
	case "basic":
		headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(cred.Username+":"+cred.Secret))
	case "apikey":
		headers["X-JFrog-Art-Api"] = cred.Secret
	case "token":
		headers["Authorization"] = "Bearer " + cred.Secret
	}
	if len(headers) == 0 {
		return nil, ""
	}
	return headers, strings.ToLower(u.Host)
}

func (r *artifactRecorder) Close() {
	_ = r.writer.Flush()
	_ = r.file.Close()
}

func (r *artifactRecorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

// Fetch 请求 URL 并记录请求；keepBody 为 false 时只统计字节数，避免把大 blob 读进内存。
func (r *artifactRecorder) Fetch(ctx context.Context, method, rawURL string, headers map[string]string, keepBody bool) ([]byte, int, http.Header, error) {
	key := method + " " + rawURL
	r.mu.Lock()
	if _, ok := r.seen[key]; ok {
		body := r.cache[key]
		r.mu.Unlock()
		if keepBody {
			return body, http.StatusOK, nil, nil
		}
		return nil, http.StatusOK, nil, nil
	}
	r.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	for k, v := range headers {
		if strings.EqualFold(k, "host") || strings.EqualFold(k, "content-length") {
			continue
		}
		req.Header.Set(k, v)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "LEAP-artifact-recorder/1")
	}
	if len(r.auth) > 0 && strings.EqualFold(req.URL.Host, r.authHost) && req.Header.Get("Authorization") == "" {
		for k, v := range r.auth {
			req.Header.Set(k, v)
		}
	}
	start := time.Now()
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()
	var body []byte
	var n int64
	if keepBody {
		body, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		n = int64(len(body))
	} else {
		n, err = io.Copy(io.Discard, resp.Body)
	}
	if err != nil {
		return nil, resp.StatusCode, resp.Header, err
	}
	line := artifactRequestLine{
		Type: "request", Method: method, URL: rawURL, Headers: sanitizeHeaders(headers),
		Status: resp.StatusCode, Bytes: n, Ms: time.Since(start).Milliseconds(),
	}
	r.mu.Lock()
	r.count++
	r.seen[key] = struct{}{}
	if keepBody {
		r.cache[key] = body
	}
	b, _ := json.Marshal(line)
	_, werr := r.writer.Write(append(b, '\n'))
	if werr == nil {
		werr = r.writer.Flush()
	}
	r.mu.Unlock()
	if werr != nil {
		return body, resp.StatusCode, resp.Header, werr
	}
	if resp.StatusCode >= 400 {
		return body, resp.StatusCode, resp.Header, fmt.Errorf("请求 %s 返回 HTTP %d", rawURL, resp.StatusCode)
	}
	return body, resp.StatusCode, resp.Header, nil
}

func sanitizeHeaders(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		switch strings.ToLower(k) {
		case "authorization", "cookie", "proxy-authorization", "host", "content-length":
			continue
		}
		out[k] = v
	}
	return out
}

// recordNpm 解析 package-lock.json；若传入 package.json，先用 npm 生成 lock。
func (m *artifactManager) recordNpm(ctx context.Context, rec *artifactRecorder, content, domain, source string, cred *protocol.CredentialSpec) error {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "{") {
		return errors.New("Npm 依赖文件必须是 JSON")
	}
	lock := []byte(content)
	if source == "package" || (source == "auto" && !strings.Contains(trimmed, "lockfileVersion")) {
		if domain == "" {
			return errors.New("用 package.json 录制时须填写目标 registry 地址")
		}
		var err error
		lock, err = m.resolveNpmLock(ctx, []byte(content), domain, cred)
		if err != nil {
			return err
		}
	}
	urls, err := collectNpmURLs(lock)
	if err != nil {
		return err
	}
	if len(urls) == 0 {
		return errors.New("package-lock.json 中没有 resolved 依赖地址（是否缺少依赖？）")
	}
	headers := map[string]string{"Accept": "application/octet-stream"}
	for _, u := range urls {
		if _, _, _, err := rec.Fetch(ctx, http.MethodGet, u, headers, false); err != nil {
			return fmt.Errorf("下载 npm 包失败: %w", err)
		}
	}
	return nil
}

func (m *artifactManager) resolveNpmLock(ctx context.Context, packageJSON []byte, registry string, cred *protocol.CredentialSpec) ([]byte, error) {
	dir, err := os.MkdirTemp("", "leap-npm-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "package.json"), packageJSON, 0o600); err != nil {
		return nil, err
	}
	npmrc := ""
	if cred != nil && strings.TrimSpace(registry) != "" {
		if u, err := url.Parse(registry); err == nil && u.Host != "" {
			authKey := "//" + u.Host + strings.TrimSuffix(u.Path, "/") + "/"
			switch cred.Kind {
			case "basic":
				npmrc = authKey + ":_auth=" + base64.StdEncoding.EncodeToString([]byte(cred.Username+":"+cred.Secret)) + "\nalways-auth=true\n"
			case "token", "apikey":
				npmrc = authKey + ":_authToken=" + cred.Secret + "\nalways-auth=true\n"
			}
		}
	}
	if npmrc != "" {
		if err := os.WriteFile(filepath.Join(dir, ".npmrc"), []byte(npmrc), 0o600); err != nil {
			return nil, err
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	npm := m.setting("npm_path", "npm")
	cmd := exec.CommandContext(runCtx, npm, "install", "--package-lock-only", "--ignore-scripts",
		"--no-audit", "--no-fund", "--registry", registry)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"npm_config_registry="+registry,
		"npm_config_cache="+filepath.Join(dir, ".npm-cache"),
		"npm_config_audit=false",
		"npm_config_fund=false",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("npm 生成 package-lock 失败: %w: %s", err, tailString(string(out), 1200))
	}
	lock, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		return nil, fmt.Errorf("npm 没有生成 package-lock.json: %w", err)
	}
	return lock, nil
}

type npmPackage struct {
	Resolved string `json:"resolved"`
	Link     bool   `json:"link"`
	// packages 段（lockfileVersion>=2）的 dependencies 是名字到版本范围的映射。
	Dependencies map[string]string `json:"dependencies"`
}

type npmLegacyPackage struct {
	Resolved     string                      `json:"resolved"`
	Dependencies map[string]npmLegacyPackage `json:"dependencies"`
}

type npmLock struct {
	LockfileVersion int                         `json:"lockfileVersion"`
	Packages        map[string]npmPackage       `json:"packages"`
	Dependencies    map[string]npmLegacyPackage `json:"dependencies"`
}

func collectNpmURLs(raw []byte) ([]string, error) {
	var doc npmLock
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析 package-lock.json 失败: %w", err)
	}
	unique := map[string]struct{}{}
	for _, p := range doc.Packages {
		if p.Link || p.Resolved == "" {
			continue
		}
		if strings.HasPrefix(p.Resolved, "http://") || strings.HasPrefix(p.Resolved, "https://") {
			unique[p.Resolved] = struct{}{}
		}
	}
	var walkLegacy func(map[string]npmLegacyPackage)
	walkLegacy = func(pkgs map[string]npmLegacyPackage) {
		for _, p := range pkgs {
			if p.Resolved == "" {
				continue
			}
			if strings.HasPrefix(p.Resolved, "http://") || strings.HasPrefix(p.Resolved, "https://") {
				unique[p.Resolved] = struct{}{}
			}
			if len(p.Dependencies) > 0 {
				walkLegacy(p.Dependencies)
			}
		}
	}
	walkLegacy(doc.Dependencies)
	urls := make([]string, 0, len(unique))
	for u := range unique {
		urls = append(urls, u)
	}
	sort.Strings(urls)
	return urls, nil
}

func tailString(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
